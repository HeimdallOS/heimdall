// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"crypto/tls"
	stdx509 "crypto/x509"
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/require"
)

// TestServingCertificateAfterClockCorrection verifies that when the cached
// serving certificate has NotBefore in the future (clock was ahead when it
// was issued, then time sync moved it back), servingCertificate issues a
// fresh certificate that is immediately valid and stays in the cache.
func TestServingCertificateAfterClockCorrection(t *testing.T) {
	t.Parallel()

	ca, err := x509.NewSelfSignedCertificateAuthority()
	require.NoError(t, err)

	// A certificate issued while the local clock was ahead is still in
	// the cache after synchronization moves the clock back.
	future, err := x509.NewKeyPair(ca,
		x509.DNSNames([]string{AggregatedServerName}),
		x509.NotBefore(time.Now().Add(time.Hour)),
		x509.NotAfter(time.Now().Add(servingCertValidity)),
		x509.ExtKeyUsage([]stdx509.ExtKeyUsage{stdx509.ExtKeyUsageServerAuth}),
	)
	require.NoError(t, err)

	pem := x509.NewCertificateAndKeyFromKeyPair(future)
	cached, err := tls.X509KeyPair(pem.Crt, pem.Key)
	require.NoError(t, err)
	cached.Leaf, err = stdx509.ParseCertificate(cached.Certificate[0])
	require.NoError(t, err)

	root := &x509.PEMEncodedCertificateAndKey{Crt: ca.CrtPEM, Key: ca.KeyPEM}
	creds := &credentials{serving: &cached, servingCA: ca.CrtPEM}
	verify := stdx509.VerifyOptions{
		DNSName: AggregatedServerName,
		Roots:   poolOf([]*x509.PEMEncodedCertificate{{Crt: ca.CrtPEM}}),
	}

	// The cached certificate is not valid yet.
	_, err = cached.Leaf.Verify(verify)
	require.ErrorContains(t, err, "not yet valid")

	// servingCertificate must discard the future-dated cert and issue a fresh one.
	current, err := creds.servingCertificate(root)
	require.NoError(t, err)

	// The new certificate must be valid right now.
	_, err = current.Leaf.Verify(verify)
	require.NoError(t, err)

	// Calling again must return the same pointer (cache hit).
	again, err := creds.servingCertificate(root)
	require.NoError(t, err)
	require.Same(t, current, again)
}
