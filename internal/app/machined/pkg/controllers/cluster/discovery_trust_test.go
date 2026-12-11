// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cluster

import (
	stdx509 "crypto/x509"
	"net"
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newServerCert issues a server certificate for the given IP address from ca.
func newServerCert(t *testing.T, ca *x509.CertificateAuthority, ip string) *stdx509.Certificate {
	t.Helper()

	pair, err := x509.NewKeyPair(ca,
		x509.IPAddresses([]net.IP{net.ParseIP(ip)}),
		x509.NotAfter(time.Now().Add(time.Hour)),
		x509.ExtKeyUsage([]stdx509.ExtKeyUsage{stdx509.ExtKeyUsageServerAuth}),
	)
	require.NoError(t, err)

	cert, err := stdx509.ParseCertificate(pair.Certificate.Certificate[0])
	require.NoError(t, err)

	return cert
}

func TestDiscoveryRootCAsTrustsMachineCA(t *testing.T) {
	t.Parallel()

	machineCA, err := x509.NewSelfSignedCertificateAuthority()
	require.NoError(t, err)

	otherCA, err := x509.NewSelfSignedCertificateAuthority()
	require.NoError(t, err)

	base := stdx509.NewCertPool()
	require.True(t, base.AppendCertsFromPEM(otherCA.CrtPEM))

	pool := discoveryRootCAs(base, machineCAsPEM([]*x509.PEMEncodedCertificate{{Crt: machineCA.CrtPEM}}))

	verify := func(pool *stdx509.CertPool, cert *stdx509.Certificate) error {
		_, err := cert.Verify(stdx509.VerifyOptions{Roots: pool, DNSName: "10.5.0.50"})

		return err
	}

	inCluster := newServerCert(t, machineCA, "10.5.0.50")
	external := newServerCert(t, otherCA, "10.5.0.50")

	// The in-cluster service is trusted through the machine CA, and the roots the node
	// already trusted keep working.
	assert.NoError(t, verify(pool, inCluster))
	assert.NoError(t, verify(pool, external))

	// The pool of the node is not modified.
	assert.Error(t, verify(base, inCluster))
}

func TestDiscoveryRootCAsWithoutMachineCAs(t *testing.T) {
	t.Parallel()

	base := stdx509.NewCertPool()

	assert.Same(t, base, discoveryRootCAs(base, nil))
	assert.Nil(t, discoveryRootCAs(nil, nil))
}

func TestMachineCAsPEM(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a\nb\n", string(machineCAsPEM([]*x509.PEMEncodedCertificate{
		{Crt: []byte("a")},
		nil,
		{Crt: []byte("b\n")},
	})))
	assert.Empty(t, machineCAsPEM(nil))
}
