// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provisioner

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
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
)

// state is what the provisioner keeps between two looks and across its restarts.
type state struct {
	// bundle holds the certificate authorities and tokens of the cluster.
	bundle *secrets.Bundle
	// members are the machines that hold etcd data, with the instance each of them had.
	members map[string]string

	data map[string][]byte
}

func (p *Provisioner) stateSecret() string { return p.Name + "-machine-secrets" }

// loadState reads the state, and generates the secrets of the cluster the first time.
func (p *Provisioner) loadState(ctx context.Context) (*state, error) {
	data, err := p.readSecret(ctx, p.stateSecret())
	if err != nil {
		return nil, err
	}

	if data == nil {
		if data, err = newBundle(); err != nil {
			return nil, err
		}

		if err := p.writeSecret(ctx, p.stateSecret(), data); err != nil {
			return nil, err
		}
	}

	loaded := &state{bundle: &secrets.Bundle{}, data: data}

	if err = yaml.Unmarshal(data[bundleKey], loaded.bundle); err != nil {
		return nil, fmt.Errorf("decoding %s of Secret %s: %w", bundleKey, p.stateSecret(), err)
	}

	loaded.bundle.Clock = secrets.NewClock()

	// An empty or damaged Secret must not turn into machines with empty certificates.
	if err = loaded.bundle.Validate(config.TalosVersionCurrent); err != nil {
		return nil, fmt.Errorf("checking %s of Secret %s: %w", bundleKey, p.stateSecret(), err)
	}

	if members, ok := data[membersKey]; ok {
		if err = json.Unmarshal(members, &loaded.members); err != nil {
			return nil, fmt.Errorf("decoding %s of Secret %s: %w", membersKey, p.stateSecret(), err)
		}
	}

	return loaded, nil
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

	encoded, err := json.Marshal(members)
	if err != nil {
		return fmt.Errorf("encoding the etcd members: %w", err)
	}

	data := maps.Clone(saved.data)
	data[membersKey] = encoded

	return p.writeSecret(ctx, p.stateSecret(), data)
}

// readSecret returns the data of a Secret, nil when it does not exist.
func (p *Provisioner) readSecret(ctx context.Context, name string) (map[string][]byte, error) {
	secret, err := p.kube.CoreV1().Secrets(p.Namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("reading Secret %s: %w", name, err)
	}

	return secret.Data, nil
}

// writeSecret creates or updates a Secret, and leaves one that has the data already alone.
func (p *Provisioner) writeSecret(ctx context.Context, name string, data map[string][]byte) error {
	api := p.kube.CoreV1().Secrets(p.Namespace)

	existing, err := api.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = api.Create(ctx, &corev1.Secret{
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
		}, metav1.CreateOptions{})
		if err != nil {
			return fmt.Errorf("creating Secret %s: %w", name, err)
		}

		return nil
	}

	if err != nil {
		return fmt.Errorf("reading Secret %s: %w", name, err)
	}

	if reflect.DeepEqual(existing.Data, data) {
		return nil
	}

	existing.Data = data

	if _, err = api.Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("updating Secret %s: %w", name, err)
	}

	return nil
}
