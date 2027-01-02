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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	talosX509 "github.com/siderolabs/crypto/x509"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

// selfSignedCA generates a minimal self-signed CA cert and returns it as PEM bytes.
func selfSignedCA(t *testing.T, cn string) []byte {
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

// newCredentials returns a credentials struct backed by an in-memory COSI state.
func newCredentials(t *testing.T) (*credentials, state.State) {
	t.Helper()

	ctx := t.Context()
	st := state.WrapCore(inmem.NewState())
	res := registry.NewResourceRegistry(st)
	require.NoError(t, res.RegisterDefault(ctx))
	require.NoError(t, res.Register(ctx, &secrets.API{}))

	// Nodename is required by kube()→adminKubeconfig path; not needed here but register it.
	nodename := k8s.NewNodename(k8s.NamespaceName, k8s.NodenameID)
	nodename.TypedSpec().Nodename = "cp-1"
	require.NoError(t, st.Create(ctx, nodename))

	return &credentials{st: st}, st
}

// populateKubernetesRoot writes a KubernetesRoot resource with the given CAs into state.
func populateKubernetesRoot(t *testing.T, st state.State, issuingCrt []byte, aggregatorCrt []byte) {
	t.Helper()

	ctx := t.Context()

	// KubernetesRoot is in the secrets namespace; use meta to register the type first.
	reg := registry.NewResourceRegistry(st)
	if err := reg.Register(ctx, &secrets.KubernetesRoot{}); err != nil {
		// ignore "already registered"
		_ = err
	}

	root := secrets.NewKubernetesRoot(secrets.KubernetesRootID)
	root.TypedSpec().IssuingCA = &talosX509.PEMEncodedCertificateAndKey{
		Crt: issuingCrt,
		Key: []byte("fake-key"), // non-empty so kubernetesRoot() guard passes
	}
	if aggregatorCrt != nil {
		root.TypedSpec().AggregatorCA = &talosX509.PEMEncodedCertificateAndKey{
			Crt: aggregatorCrt,
		}
	}

	require.NoError(t, st.Create(ctx, root))
}

// TestAggregatorCAs_FromKubernetesRoot checks the happy path where AggregatorCA is set.
func TestAggregatorCAs_FromKubernetesRoot(t *testing.T) {
	t.Parallel()

	creds, st := newCredentials(t)
	aggregatorCA := selfSignedCA(t, "aggregator-ca")
	issuingCA := selfSignedCA(t, "kubernetes")
	populateKubernetesRoot(t, st, issuingCA, aggregatorCA)

	root, err := creds.kubernetesRoot(t.Context())
	require.NoError(t, err)

	pool, err := creds.aggregatorCAs(t.Context(), root)
	require.NoError(t, err)
	assert.NotNil(t, pool)
}

// TestAggregatorCAs_FallbackConfigMap checks that when AggregatorCA is nil, aggregatorCAs reads
// the requestheader-client-ca-file from the extension-apiserver-authentication ConfigMap.
func TestAggregatorCAs_FallbackConfigMap(t *testing.T) {
	t.Parallel()

	creds, st := newCredentials(t)
	issuingCA := selfSignedCA(t, "kubernetes")
	populateKubernetesRoot(t, st, issuingCA, nil) // no AggregatorCA

	aggregatorCA := selfSignedCA(t, "aggregator-ca-from-configmap")

	// Inject a fake kube client that serves the ConfigMap.
	fakeKube := fake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "extension-apiserver-authentication",
			Namespace: "kube-system",
		},
		Data: map[string]string{
			"requestheader-client-ca-file": string(aggregatorCA),
		},
	})
	creds.kubeClients = fakeKube
	creds.kubeconfig = "injected"

	root, err := creds.kubernetesRoot(t.Context())
	require.NoError(t, err)

	pool, err := creds.aggregatorCAs(t.Context(), root)
	require.NoError(t, err)
	assert.NotNil(t, pool, "expected a non-nil pool from ConfigMap fallback")
}

// TestAggregatorCAs_FallbackConfigMap_Missing checks the error path when the ConfigMap has no
// requestheader-client-ca-file key.
func TestAggregatorCAs_FallbackConfigMap_Missing(t *testing.T) {
	t.Parallel()

	creds, st := newCredentials(t)
	issuingCA := selfSignedCA(t, "kubernetes")
	populateKubernetesRoot(t, st, issuingCA, nil)

	fakeKube := fake.NewClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "extension-apiserver-authentication",
			Namespace: "kube-system",
		},
		Data: map[string]string{}, // empty — no requestheader-client-ca-file
	})
	creds.kubeClients = fakeKube
	creds.kubeconfig = "injected"

	root, err := creds.kubernetesRoot(t.Context())
	require.NoError(t, err)

	_, err = creds.aggregatorCAs(t.Context(), root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requestheader-client-ca-file is missing")
}

// TestCaBundle_NilIssuingCA checks that caBundle returns nil when IssuingCA is nil.
func TestCaBundle_NilIssuingCA(t *testing.T) {
	t.Parallel()

	spec := &secrets.KubernetesRootSpec{IssuingCA: nil}
	assert.Nil(t, caBundle(spec))
}

// TestCaBundle_EmptyCrt checks that caBundle returns nil when IssuingCA.Crt is empty.
func TestCaBundle_EmptyCrt(t *testing.T) {
	t.Parallel()

	spec := &secrets.KubernetesRootSpec{
		IssuingCA: &talosX509.PEMEncodedCertificateAndKey{Crt: nil, Key: []byte("key")},
	}
	assert.Nil(t, caBundle(spec))
}

// TestCaBundle_Valid checks that caBundle returns non-nil bytes when IssuingCA.Crt is set.
func TestCaBundle_Valid(t *testing.T) {
	t.Parallel()

	crt := selfSignedCA(t, "kubernetes")
	spec := &secrets.KubernetesRootSpec{
		IssuingCA: &talosX509.PEMEncodedCertificateAndKey{Crt: crt, Key: []byte("key")},
	}
	bundle := caBundle(spec)
	assert.NotNil(t, bundle)
	assert.Equal(t, crt, bundle)
}
