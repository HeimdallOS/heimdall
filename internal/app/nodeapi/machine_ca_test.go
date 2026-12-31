// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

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

// newMachineCATestCA returns a PEM-encoded self-signed CA certificate for tests.
func newMachineCATestCA(t *testing.T, cn string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// newMachineCAState returns an in-memory COSI state with an OSRoot resource holding crt.
func newMachineCAState(t *testing.T, crt []byte) state.State {
	t.Helper()
	ctx := t.Context()
	st := state.WrapCore(inmem.NewState())
	reg := registry.NewResourceRegistry(st)
	require.NoError(t, reg.RegisterDefault(ctx))
	// OSRoot is in the secrets namespace and must be registered explicitly.
	if err := reg.Register(ctx, &secrets.OSRoot{}); err != nil {
		// ignore "already registered" — RegisterDefault may have added it
		_ = err
	}
	require.NoError(t, reg.Register(ctx, &meta.ResourceDefinition{}))
	osRoot := secrets.NewOSRoot(secrets.OSRootID)
	osRoot.TypedSpec().IssuingCA = &talosX509.PEMEncodedCertificateAndKey{
		Crt: crt,
		Key: []byte("fake-key"),
	}
	require.NoError(t, st.Create(ctx, osRoot))
	return st
}

func newMachineCAServer(t *testing.T, st state.State, kube kubernetes.Interface) *Server {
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

	caPEM := newMachineCATestCA(t, "test-machine-ca")
	kube := fake.NewClientset()
	s := newMachineCAServer(t, newMachineCAState(t, caPEM), kube)

	require.NoError(t, s.publishMachineCA(ctx))

	cm, err := kube.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, MachineCAConfigMap, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, string(caPEM), cm.Data[MachineCAConfigMapKey])
	assert.Equal(t, fieldManager, cm.Labels["app.kubernetes.io/managed-by"])
}

func TestPublishMachineCA_UpdatesConfigMap(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	oldCA := newMachineCATestCA(t, "old-ca")
	newCA := newMachineCATestCA(t, "new-ca")
	kube := fake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: MachineCAConfigMap, Namespace: ServiceNamespace},
		Data:       map[string]string{MachineCAConfigMapKey: string(oldCA)},
	})
	s := newMachineCAServer(t, newMachineCAState(t, newCA), kube)

	require.NoError(t, s.publishMachineCA(ctx))

	cm, err := kube.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, MachineCAConfigMap, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, string(newCA), cm.Data[MachineCAConfigMapKey])
}

func TestPublishMachineCA_MissingOSRoot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// State with no OSRoot resource at all.
	st := state.WrapCore(inmem.NewState())
	reg := registry.NewResourceRegistry(st)
	require.NoError(t, reg.RegisterDefault(ctx))
	if err := reg.Register(ctx, &secrets.OSRoot{}); err != nil {
		_ = err
	}

	s := newMachineCAServer(t, st, fake.NewClientset())
	err := s.publishMachineCA(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "machine CA")
}

func TestPublishMachineCA_IncludesAcceptedCAs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	issuingCA := newMachineCATestCA(t, "issuing-ca")
	acceptedCA := newMachineCATestCA(t, "accepted-ca")

	st := state.WrapCore(inmem.NewState())
	reg := registry.NewResourceRegistry(st)
	require.NoError(t, reg.RegisterDefault(ctx))
	if err := reg.Register(ctx, &secrets.OSRoot{}); err != nil {
		_ = err
	}
	require.NoError(t, reg.Register(ctx, &meta.ResourceDefinition{}))
	osRoot := secrets.NewOSRoot(secrets.OSRootID)
	osRoot.TypedSpec().IssuingCA = &talosX509.PEMEncodedCertificateAndKey{
		Crt: issuingCA, Key: []byte("fake-key"),
	}
	osRoot.TypedSpec().AcceptedCAs = []*talosX509.PEMEncodedCertificate{
		{Crt: acceptedCA},
	}
	require.NoError(t, st.Create(ctx, osRoot))

	kube := fake.NewClientset()
	s := newMachineCAServer(t, st, kube)
	require.NoError(t, s.publishMachineCA(ctx))

	cm, err := kube.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, MachineCAConfigMap, metav1.GetOptions{})
	require.NoError(t, err)
	// Bundle must contain both CAs.
	assert.Contains(t, cm.Data[MachineCAConfigMapKey], string(issuingCA))
	assert.Contains(t, cm.Data[MachineCAConfigMapKey], string(acceptedCA))
}
