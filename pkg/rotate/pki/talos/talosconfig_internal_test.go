// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	stdx509 "crypto/x509"
	"encoding/base64"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"
	"github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
)

const testNode = "10.5.0.2"

func newTestCA(t *testing.T) *x509.PEMEncodedCertificateAndKey {
	t.Helper()

	ca, err := secrets.NewTalosCA(time.Now(), config.TalosVersionCurrent)
	require.NoError(t, err)

	return x509.NewCertificateAndKeyFromCertificateAuthority(ca)
}

// newNodeCertificate issues the certificate which a node shows to its clients.
func newNodeCertificate(t *testing.T, issuer *x509.PEMEncodedCertificateAndKey) *stdx509.Certificate {
	t.Helper()

	ca, err := x509.NewCertificateAuthorityFromCertificateAndKey(issuer)
	require.NoError(t, err)

	keyPair, err := x509.NewKeyPair(ca,
		x509.IPAddresses([]net.IP{net.ParseIP(testNode)}),
		x509.ExtKeyUsage([]stdx509.ExtKeyUsage{stdx509.ExtKeyUsageServerAuth}),
	)
	require.NoError(t, err)

	cert, err := stdx509.ParseCertificate(keyPair.Certificate.Certificate[0])
	require.NoError(t, err)

	return cert
}

func newTestRotator(t *testing.T) (*rotator, *x509.PEMEncodedCertificateAndKey) {
	t.Helper()

	oldCA := newTestCA(t)

	r := &rotator{
		opts: Options{
			ContextName: "test",
			Endpoints:   []string{testNode},
			NewTalosCA:  newTestCA(t),
			Printf:      t.Logf,
		},
		currentCA: oldCA.Crt,
	}

	require.NoError(t, r.generateClients(t.Context()))

	t.Cleanup(func() {
		assert.NoError(t, r.intermediateClient.Close())
		assert.NoError(t, r.newClient.Close())
	})

	return r, oldCA
}

// TestSavedTalosconfig checks that the talosconfig works with a node on either side of the switch.
func TestSavedTalosconfig(t *testing.T) {
	t.Parallel()

	r, oldCA := newTestRotator(t)

	var saved *clientconfig.Config

	r.opts.SaveTalosconfig = func(talosconfig *clientconfig.Config) error {
		saved = talosconfig

		return nil
	}

	require.NoError(t, r.saveTalosconfig())
	require.NotNil(t, saved)

	// both certificates come from the file in the way a client reads it
	contents, err := saved.Bytes()
	require.NoError(t, err)

	saved, err = clientconfig.FromBytes(contents)
	require.NoError(t, err)

	talosContext := saved.Contexts[saved.Context]

	trustedCAs, err := base64.StdEncoding.DecodeString(talosContext.CA)
	require.NoError(t, err)

	trusted := stdx509.NewCertPool()
	require.True(t, trusted.AppendCertsFromPEM(trustedCAs))

	for name, issuer := range map[string]*x509.PEMEncodedCertificateAndKey{
		"before the switch": oldCA,
		"after the switch":  r.opts.NewTalosCA,
	} {
		_, err = newNodeCertificate(t, issuer).Verify(stdx509.VerifyOptions{DNSName: testNode, Roots: trusted})
		assert.NoError(t, err, name)
	}

	// every node accepts the new CA by then, and in the end nothing else
	clientCrt, err := base64.StdEncoding.DecodeString(talosContext.Crt)
	require.NoError(t, err)

	clientCert, err := (&x509.PEMEncodedCertificate{Crt: clientCrt}).GetCert()
	require.NoError(t, err)

	accepted := stdx509.NewCertPool()
	require.True(t, accepted.AppendCertsFromPEM(r.opts.NewTalosCA.Crt))

	_, err = clientCert.Verify(stdx509.VerifyOptions{Roots: accepted, KeyUsages: []stdx509.ExtKeyUsage{stdx509.ExtKeyUsageClientAuth}})
	assert.NoError(t, err)
}

// TestFinalTalosconfig checks that the old CA is not trusted after the rotation.
func TestFinalTalosconfig(t *testing.T) {
	t.Parallel()

	r, _ := newTestRotator(t)

	trustedCAs, err := base64.StdEncoding.DecodeString(r.newTalosconfig.Contexts["test"].CA)
	require.NoError(t, err)

	assert.Equal(t, string(r.opts.NewTalosCA.Crt), string(trustedCAs))
}

func TestSaveTalosconfigFailure(t *testing.T) {
	t.Parallel()

	errSave := errors.New("disk is full")

	r := rotator{opts: Options{
		SaveTalosconfig: func(*clientconfig.Config) error { return errSave },
	}}

	err := r.saveTalosconfig()
	require.ErrorIs(t, err, errSave)
	assert.ErrorContains(t, err, "the nodes still use the old HeimdallOS API CA")
}

func TestSaveTalosconfigDryRun(t *testing.T) {
	t.Parallel()

	r := rotator{opts: Options{
		DryRun: true,
		SaveTalosconfig: func(*clientconfig.Config) error {
			t.Error("the talosconfig of a dry run is useless, as its CA is thrown away")

			return nil
		},
	}}

	require.NoError(t, r.saveTalosconfig())
}
