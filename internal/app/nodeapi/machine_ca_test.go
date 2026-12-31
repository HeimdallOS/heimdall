// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"context"
	"testing"

	"github.com/cosi-project/runtime/pkg/resource/meta"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"github.com/cosi-project/runtime/pkg/state/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	talosX509 "github.com/siderolabs/crypto/x509"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

func newStateWithOSRoot(t *testing.T, crt []byte) state.State {
	t.Helper()
	ctx := t.Context()
	st := state.WrapCore(inmem.NewState())
	reg := registry.NewResourceRegistry(st)
	require.NoError(t, reg.RegisterDefault(ctx))
	require.NoError(t, reg.Register(ctx, &meta.ResourceDefinition{}))
	osRoot := secrets.NewOSRoot(secrets.OSRootID)
	osRoot.TypedSpec().IssuingCA = &talosX509.PEMEncodedCertificateAndKey{
		Crt: crt,
		Key: []byte("fake-key"),
	}
	require.NoError(t, st.Create(ctx, osRoot))
	return st
}

func fakeServer(t *testing.T, st state.State, kube kubernetes.Interface) *Server {
	t.Helper()
	s := &Server{
		creds:  &credentials{st: st},
		logger: zaptest.NewLogger(t),
	}
	s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return kube, nil }
	return s
}

func TestPublishMachineCA_CreatesConfigMap(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	caPEM := selfSignedCA(t, "test-machine-ca")
	kube := fake.NewClientset()
	s := fakeServer(t, newStateWithOSRoot(t, caPEM), kube)

	require.NoError(t, s.publishMachineCA(ctx))

	cm, err := kube.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, MachineCAConfigMap, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, string(caPEM), cm.Data[MachineCAConfigMapKey])
}

func TestPublishMachineCA_UpdatesConfigMap(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	oldCA := selfSignedCA(t, "old-ca")
	newCA := selfSignedCA(t, "new-ca")
	kube := fake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: MachineCAConfigMap, Namespace: ServiceNamespace},
		Data:       map[string]string{MachineCAConfigMapKey: string(oldCA)},
	})
	s := fakeServer(t, newStateWithOSRoot(t, newCA), kube)

	require.NoError(t, s.publishMachineCA(ctx))

	cm, err := kube.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, MachineCAConfigMap, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, string(newCA), cm.Data[MachineCAConfigMapKey])
}

func TestPublishMachineCA_MissingOSRoot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	st := state.WrapCore(inmem.NewState())
	reg := registry.NewResourceRegistry(st)
	require.NoError(t, reg.RegisterDefault(ctx))
	require.NoError(t, reg.Register(ctx, &meta.ResourceDefinition{}))

	s := fakeServer(t, st, fake.NewClientset())

	err := s.publishMachineCA(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "machine CA")
}
