// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

const (
	// MachineCAConfigMap is the name of the ConfigMap in kube-system that holds the machine CA
	// certificates. It follows the same pattern as kube-root-ca.crt and lets pods verify node
	// API server certificates without copying files out of a talosconfig.
	MachineCAConfigMap = "machine-ca"

	// MachineCAConfigMapKey is the key in the ConfigMap data that holds the PEM-encoded bundle
	// of all accepted machine CA certificates.
	MachineCAConfigMapKey = "ca.crt"
)

// publishMachineCALoop keeps the machine-ca ConfigMap up to date in kube-system. It runs on
// control plane nodes alongside registerLoop.
func (s *Server) publishMachineCALoop(ctx context.Context) {
	for {
		controlPlane, err := s.local.isControlPlane(ctx)
		switch {
		case err != nil:
			s.logger.Info("cannot tell whether this is a control plane node", zap.Error(err))
		case controlPlane:
			if err := s.publishMachineCA(ctx); err != nil {
				s.logger.Info("the machine CA ConfigMap is not up to date yet", zap.Error(err))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(registerInterval):
		}
	}
}

// publishMachineCA reads the machine CA from COSI state and writes it to the machine-ca ConfigMap
// in kube-system, creating or updating it. The ConfigMap holds only the public certificate, never
// the private key.
func (s *Server) publishMachineCA(ctx context.Context) error {
	osRoot, err := safe.StateGetByID[*secrets.OSRoot](ctx, s.creds.st, secrets.OSRootID)
	if err != nil {
		return fmt.Errorf("reading the machine CA from node state: %w", err)
	}
	spec := osRoot.TypedSpec()
	if spec.IssuingCA == nil || len(spec.IssuingCA.Crt) == 0 {
		return fmt.Errorf("the machine CA is not ready yet")
	}

	// Build a bundle of all accepted CAs, without the issuing key.
	var bundle []byte
	bundle = append(bundle, spec.IssuingCA.Crt...)
	for _, ca := range spec.AcceptedCAs {
		if ca != nil && len(ca.Crt) > 0 && !bytes.Contains(bundle, ca.Crt) {
			bundle = append(bundle, ca.Crt...)
		}
	}

	kube, err := s.kubeClient(ctx)
	if err != nil {
		return fmt.Errorf("creating a Kubernetes client: %w", err)
	}

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      MachineCAConfigMap,
			Namespace: ServiceNamespace,
			Labels:    map[string]string{"app.kubernetes.io/managed-by": fieldManager},
		},
		Data: map[string]string{
			MachineCAConfigMapKey: string(bundle),
		},
	}

	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	_, err = kube.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, MachineCAConfigMap, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		if _, err = kube.CoreV1().ConfigMaps(ServiceNamespace).Create(ctx, cm, metav1.CreateOptions{
			FieldManager: fieldManager,
		}); err != nil {
			return fmt.Errorf("creating the %s ConfigMap: %w", MachineCAConfigMap, err)
		}
		s.logger.Info("created the machine CA ConfigMap",
			zap.String("namespace", ServiceNamespace),
			zap.String("name", MachineCAConfigMap))
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking whether the %s ConfigMap exists: %w", MachineCAConfigMap, err)
	}

	// Update if the data changed.
	if _, err = kube.CoreV1().ConfigMaps(ServiceNamespace).Update(ctx, cm, metav1.UpdateOptions{
		FieldManager: fieldManager,
	}); err != nil {
		return fmt.Errorf("updating the %s ConfigMap: %w", MachineCAConfigMap, err)
	}
	return nil
}
