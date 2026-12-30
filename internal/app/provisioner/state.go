// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provisioner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"go.yaml.in/yaml/v4"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
)

// Keys of the Secret with the state of the provisioner.
const (
	bundleKey  = "secrets.yaml"
	membersKey = "etcd-members.json"
	addressKey = "external-address.json"
)

// state is what the provisioner keeps between two looks and across its restarts.
type state struct {
	// bundle holds the certificate authorities and tokens of the cluster.
	bundle *secrets.Bundle
	// members are the machines that hold etcd data, with the instance each of them had.
	members map[string]string
	// address is the address for clients outside that the machine configurations name.
	address publishedAddress

	// secret is the Secret as it was read. Its resourceVersion makes an update fail when somebody
	// else has changed the state since.
	secret *corev1.Secret
}

// publishedAddress is an address and the time from which on machines learned it.
type publishedAddress struct {
	Host  string    `json:"host"`
	Since time.Time `json:"since"`
}

func (p *Provisioner) stateSecret() string { return p.Name + "-machine-secrets" }

// loadState reads the state, and generates the secrets of the cluster the first time.
func (p *Provisioner) loadState(ctx context.Context) (*state, error) {
	secret, err := p.readSecret(ctx, p.stateSecret())
	if err != nil {
		return nil, err
	}

	if len(secret.Data) == 0 {
		if secret, err = p.newState(ctx, secret); err != nil {
			return nil, err
		}
	}

	loaded := &state{bundle: &secrets.Bundle{}, secret: secret}

	if err = yaml.Unmarshal(secret.Data[bundleKey], loaded.bundle); err != nil {
		return nil, fmt.Errorf("decoding %s of Secret %s: %w", bundleKey, secret.Name, err)
	}

	loaded.bundle.Clock = secrets.NewClock()

	// A damaged Secret must not turn into machines with empty certificates.
	if err = loaded.bundle.Validate(config.TalosVersionCurrent); err != nil {
		return nil, fmt.Errorf("checking %s of Secret %s: %w", bundleKey, secret.Name, err)
	}

	for key, into := range map[string]any{membersKey: &loaded.members, addressKey: &loaded.address} {
		encoded, ok := secret.Data[key]
		if !ok {
			continue
		}

		if err = json.Unmarshal(encoded, into); err != nil {
			return nil, fmt.Errorf("decoding %s of Secret %s: %w", key, secret.Name, err)
		}
	}

	return loaded, nil
}

// newState fills the empty Secret of the chart with the secrets of a new cluster.
func (p *Provisioner) newState(ctx context.Context, empty *corev1.Secret) (*corev1.Secret, error) {
	pods, err := p.kube.CoreV1().Pods(p.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "app.kubernetes.io/instance=" + p.Name + "," + MachineLabel,
	})
	if err != nil {
		return nil, fmt.Errorf("listing the pods of the machines: %w", err)
	}

	// The pod of a new machine is pending until the machine has its configuration. One that got
	// further belongs to a cluster whose secrets are lost, and new ones would lock everybody out.
	for i := range pods.Items {
		if pod := &pods.Items[i]; pod.Status.Phase != corev1.PodPending && pod.Status.Phase != "" {
			return nil, fmt.Errorf("the Secret %s is empty, but pod %s has run a machine of this cluster: restore the Secret from a backup",
				empty.Name, pod.Name)
		}
	}

	data, err := newBundle()
	if err != nil {
		return nil, err
	}

	return p.updateSecret(ctx, empty, data)
}

func newBundle() (map[string][]byte, error) {
	bundle, err := secrets.NewBundle(secrets.NewFixedClock(time.Now()), config.TalosVersionCurrent)
	if err != nil {
		return nil, fmt.Errorf("generating the secrets of the cluster: %w", err)
	}

	encoded, err := yaml.Marshal(bundle)
	if err != nil {
		return nil, fmt.Errorf("encoding the secrets of the cluster: %w", err)
	}

	return map[string][]byte{bundleKey: encoded}, nil
}

// saveMembers records the machines that hold etcd data, when the record changed.
func (p *Provisioner) saveMembers(ctx context.Context, saved *state, members map[string]string) error {
	if maps.Equal(saved.members, members) {
		return nil
	}

	if err := p.save(ctx, saved, membersKey, members); err != nil {
		return err
	}

	saved.members = members

	return nil
}

// saveAddress records the address for clients outside, when it changed.
func (p *Provisioner) saveAddress(ctx context.Context, saved *state, host string) error {
	if saved.address.Host == host {
		return nil
	}

	address := publishedAddress{Host: host, Since: time.Now().Truncate(time.Second)}
	if err := p.save(ctx, saved, addressKey, address); err != nil {
		return err
	}

	saved.address = address

	return nil
}

func (p *Provisioner) save(ctx context.Context, saved *state, key string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encoding %s: %w", key, err)
	}

	data := maps.Clone(saved.secret.Data)
	data[key] = encoded

	saved.secret, err = p.updateSecret(ctx, saved.secret, data)

	return err
}

// readSecret reads one of the Secrets that the chart creates empty.
func (p *Provisioner) readSecret(ctx context.Context, name string) (*corev1.Secret, error) {
	secret, err := p.kube.CoreV1().Secrets(p.Namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("reading Secret %s, which belongs to the release: %w", name, err)
	}

	return secret, nil
}

// updateSecret replaces the data of a Secret that was read before, and leaves one that has the
// data already alone. It fails when the Secret has changed since it was read.
func (p *Provisioner) updateSecret(ctx context.Context, read *corev1.Secret, data map[string][]byte) (*corev1.Secret, error) {
	if maps.EqualFunc(read.Data, data, bytes.Equal) {
		return read, nil
	}

	changed := read.DeepCopy()
	changed.Data = data

	updated, err := p.kube.CoreV1().Secrets(p.Namespace).Update(ctx, changed, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("updating Secret %s: %w", read.Name, err)
	}

	return updated, nil
}

// putConfig creates or replaces the configuration of a machine.
//
// A machine starts as soon as its Secret exists, so the chart can't create this one empty. The
// provisioner may therefore create Secrets, and has no right to read those that it creates: with
// both rights it could create a token Secret for any service account of the namespace and read it.
func (p *Provisioner) putConfig(ctx context.Context, name string, data map[string][]byte) error {
	if maps.EqualFunc(p.written[name], data, bytes.Equal) {
		return nil
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       p.Namespace,
			OwnerReferences: []metav1.OwnerReference{p.Owner},
			Labels: map[string]string{
				"app.kubernetes.io/name":       "heimdallos",
				"app.kubernetes.io/instance":   p.Name,
				"app.kubernetes.io/managed-by": "heimdall-provisioner",
			},
		},
		Type: corev1.SecretTypeOpaque,
		Data: data,
	}

	api := p.kube.CoreV1().Secrets(p.Namespace)

	_, err := api.Create(ctx, secret, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		_, err = api.Update(ctx, secret, metav1.UpdateOptions{})
	}

	if err != nil {
		return fmt.Errorf("writing Secret %s: %w", name, err)
	}

	p.written[name] = data

	return nil
}
