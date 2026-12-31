// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/pkg/certtime"
)

func TestServingCertificateOnControlPlaneWithSlowClock(t *testing.T) {
	t.Parallel()

	ca, err := x509.NewSelfSignedCertificateAuthority(x509.ECDSA(true))
	require.NoError(t, err)

	cert, err := new(credentials).servingCertificate(&x509.PEMEncodedCertificateAndKey{Crt: ca.CrtPEM, Key: ca.KeyPEM})
	require.NoError(t, err)

	require.WithinDuration(t, time.Now().Add(-certtime.ClockSkew), cert.Leaf.NotBefore, time.Minute)
}
