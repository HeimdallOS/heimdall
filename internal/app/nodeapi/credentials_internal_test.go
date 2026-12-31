// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	talosX509 "github.com/siderolabs/crypto/x509"
)

// TestServingCertificate_RefreshesWhenNotBeforeIsInFuture checks that the cache is invalidated
// when the cached certificate has a NotBefore in the future, which happens when the clock moved
// back after the certificate was issued.
func TestServingCertificate_RefreshesWhenNotBeforeIsInFuture(t *testing.T) {
	t.Parallel()

	issuingCA := selfSignedCA(t, "kubernetes")
	creds := &credentials{}

	// Build a certificate with NotBefore one hour from now.
	futureKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	futureTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(99),
		Subject:      pkix.Name{CommonName: AggregatedServerName},
		NotBefore:    time.Now().Add(time.Hour), // clock moved back — cert is not valid yet
		NotAfter:     time.Now().Add(90 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	futureDER, err := x509.CreateCertificate(rand.Reader, futureTemplate, futureTemplate,
		&futureKey.PublicKey, futureKey)
	require.NoError(t, err)

	futureCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: futureDER})
	futureKeyDER, err := x509.MarshalECPrivateKey(futureKey)
	require.NoError(t, err)
	futureKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: futureKeyDER})

	tlsCert, err := tls.X509KeyPair(futureCertPEM, futureKeyPEM)
	require.NoError(t, err)
	tlsCert.Leaf, err = x509.ParseCertificate(futureDER)
	require.NoError(t, err)

	// Inject the future-dated cert into the cache.
	creds.mu.Lock()
	creds.serving = &tlsCert
	creds.servingCA = issuingCA
	creds.mu.Unlock()

	// servingCertificate must not return the cached cert. It will try to issue
	// a new one, which fails because the CA key is not a real key, but the
	// important thing is that the cached cert was not returned.
	_, err = creds.servingCertificate(&talosX509.PEMEncodedCertificateAndKey{
		Crt: issuingCA,
		Key: []byte("not-a-real-key"),
	})
	require.Error(t, err,
		"servingCertificate must not return a cached cert whose NotBefore is in the future")
	// The error must come from CA key parsing, not from returning the invalid cert.
	assert.Contains(t, err.Error(), "cluster CA",
		"error should come from CA loading, confirming the cache was bypassed")
}
