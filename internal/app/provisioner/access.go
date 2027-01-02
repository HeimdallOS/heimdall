// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provisioner

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"time"

	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/tools/clientcmd"

	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

const (
	// renewBefore is how long before their end the published certificates, valid for a year, are
	// issued again.
	renewBefore = 60 * 24 * time.Hour

	talosconfigKey = "talosconfig"
	// kubeconfigKey is the kubeconfig for pods of the surrounding cluster. The four keys of the
	// Secret are those of the Kubernetes application of Cozystack, so what reads one reads the other.
	kubeconfigKey = "admin.svc"
)

func (p *Provisioner) kubeconfigSecret() string { return p.Name + "-admin-kubeconfig" }
func (p *Provisioner) nodeAPISecret() string    { return p.Name + "-node-api" }

// publish writes the credentials for the node API and, once the cluster serves it, for the
// Kubernetes API.
func (p *Provisioner) publish(ctx context.Context, bundle *secrets.Bundle, reach addresses, machines []Machine) error {
	if err := p.publishTalosconfig(ctx, bundle, machines); err != nil {
		return err
	}

	existing, err := p.readSecret(ctx, p.kubeconfigSecret())
	if err != nil {
		return err
	}

	if current := existing.Data[kubeconfigKey]; !kubeconfigExpires(current, renewBefore) {
		// The address for clients outside may have changed.
		return p.publishKubeconfig(ctx, existing, current, reach)
	}

	err = fmt.Errorf("%w for a control plane machine to become an etcd member", errWaiting)

	for _, m := range machines {
		if m.Etcd == nil || m.Etcd.Phase != etcd.MembershipPhaseMember {
			continue
		}

		var kubeconfig []byte

		// The Service only passes connections on a few seconds after the machine is ready. So its
		// address has to answer, or the first request with the kubeconfig would fail.
		if kubeconfig, err = p.nodes.Kubeconfig(ctx, bundle, m.Address, p.serviceName()); err == nil {
			return p.publishKubeconfig(ctx, existing, kubeconfig, reach)
		}

		err = fmt.Errorf("getting a kubeconfig from %s: %w", m.Name, err)
	}

	return err
}

// publishKubeconfig writes the kubeconfig with the addresses that clients inside and outside use.
func (p *Provisioner) publishKubeconfig(ctx context.Context, existing *corev1.Secret, kubeconfig []byte, reach addresses) error {
	inside, err := withServer(kubeconfig, p.serviceName())
	if err != nil {
		return err
	}

	outside := inside
	if reach.host != "" {
		if outside, err = withServer(kubeconfig, reach.host); err != nil {
			return err
		}
	}

	updated, err := p.updateSecret(ctx, existing, map[string][]byte{
		"admin.conf":       outside,
		"super-admin.conf": outside,
		kubeconfigKey:      inside,
		"super-admin.svc":  inside,
	})
	if err != nil {
		return err
	}

	if updated != existing {
		p.logger.Info("the Kubernetes API is ready, its kubeconfig is published", zap.String("secret", existing.Name))
	}

	return nil
}

func withServer(kubeconfig []byte, host string) ([]byte, error) {
	loaded, err := clientcmd.Load(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("decoding the kubeconfig: %w", err)
	}

	for _, cluster := range loaded.Clusters {
		cluster.Server = kubernetesURL(host)
	}

	encoded, err := clientcmd.Write(*loaded)
	if err != nil {
		return nil, fmt.Errorf("encoding the kubeconfig: %w", err)
	}

	return encoded, nil
}

// kubeconfigExpires reports whether the kubeconfig is missing or ends within d.
func kubeconfigExpires(kubeconfig []byte, d time.Duration) bool {
	config, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)

	return err != nil || certificateExpires(config.CertData, d)
}

// publishTalosconfig writes the client configuration of the node API. It names the control plane
// machines by their addresses, which change when a machine is replaced.
func (p *Provisioner) publishTalosconfig(ctx context.Context, bundle *secrets.Bundle, machines []Machine) error {
	existing, err := p.readSecret(ctx, p.nodeAPISecret())
	if err != nil {
		return err
	}

	config, err := clientconfig.FromBytes(existing.Data[talosconfigKey])
	if err != nil || talosconfigExpires(config, renewBefore) {
		certificate, issueErr := bundle.GenerateTalosAPIClientCertificate(role.MakeSet(role.Admin))
		if issueErr != nil {
			return fmt.Errorf("issuing the client certificate of the node API: %w", issueErr)
		}

		config = clientconfig.NewConfig(p.Name, []string{p.nodeAPIName()}, bundle.Certs.OS.Crt, certificate)
	}

	nodes := make([]string, 0, len(machines))

	for _, m := range machines {
		if m.Address != "" {
			nodes = append(nodes, m.Address)
		}
	}

	config.Contexts[config.Context].Nodes = nodes

	encoded, err := config.Bytes()
	if err != nil {
		return fmt.Errorf("encoding the client configuration of the node API: %w", err)
	}

	_, err = p.updateSecret(ctx, existing, map[string][]byte{talosconfigKey: encoded})

	return err
}

func talosconfigExpires(config *clientconfig.Config, d time.Duration) bool {
	current, ok := config.Contexts[config.Context]
	if !ok {
		return true
	}

	certificate, err := base64.StdEncoding.DecodeString(current.Crt)

	return err != nil || certificateExpires(certificate, d)
}

// certificateExpires reports whether the PEM certificate is unreadable or ends within d.
func certificateExpires(encoded []byte, d time.Duration) bool {
	block, _ := pem.Decode(encoded)
	if block == nil {
		return true
	}

	certificate, err := x509.ParseCertificate(block.Bytes)

	return err != nil || time.Until(certificate.NotAfter) < d
}
