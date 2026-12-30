// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package secrets

import (
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsFresh(t *testing.T) {
	ca, err := x509.NewSelfSignedCertificateAuthority(x509.ECDSA(true))
	require.NoError(t, err)

	other, err := x509.NewSelfSignedCertificateAuthority(x509.ECDSA(true))
	require.NoError(t, err)

	server, err := signNodeMetrics(&x509.PEMEncodedCertificateAndKey{Crt: ca.CrtPEM, Key: ca.KeyPEM})
	require.NoError(t, err)

	accepted := []*x509.PEMEncodedCertificate{{Crt: ca.CrtPEM}}
	now := time.Now()

	assert.True(t, isFresh(server, accepted, now.Add(time.Minute)))
	assert.True(t, isFresh(server, accepted, now.Add(x509.DefaultCertificateValidityDuration/2-time.Minute)))
	assert.False(t, isFresh(server, accepted, now.Add(x509.DefaultCertificateValidityDuration/2+time.Minute)), "too old")
	assert.False(t, isFresh(server, accepted, now.Add(-time.Hour)), "not valid yet, after the clock went back")
	assert.False(t, isFresh(server, []*x509.PEMEncodedCertificate{{Crt: other.CrtPEM}}, now.Add(time.Minute)), "other CA")
	assert.False(t, isFresh(nil, accepted, now))
}
