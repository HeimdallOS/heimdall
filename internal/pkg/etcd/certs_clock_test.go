// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd_test

import (
	stdx509 "crypto/x509"
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/pkg/etcd"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
)

func TestNewCertificatesOnMachineWithSlowClock(t *testing.T) {
	t.Parallel()

	ca, err := x509.NewSelfSignedCertificateAuthority(x509.ECDSA(true), x509.NotBefore(time.Now().Add(-48*time.Hour)))
	require.NoError(t, err)

	roots := stdx509.NewCertPool()
	roots.AddCert(ca.Crt)

	generator := etcd.CertificateGenerator{
		CA:             &x509.PEMEncodedCertificateAndKey{Crt: ca.CrtPEM, Key: ca.KeyPEM},
		NodeAddresses:  network.NewNodeAddress(network.NamespaceName, network.NodeAddressAccumulativeID),
		HostnameStatus: network.NewHostnameStatus(network.NamespaceName, network.HostnameID),
	}
	generator.HostnameStatus.TypedSpec().Hostname = "node1"

	for _, issuer := range []struct {
		name  string
		issue func() (*x509.PEMEncodedCertificateAndKey, error)
	}{
		{"peer", generator.GeneratePeerCert},
		{"server", generator.GenerateServerCert},
		{"client", func() (*x509.PEMEncodedCertificateAndKey, error) { return generator.GenerateClientCert("talos") }},
	} {
		pair, err := issuer.issue()
		require.NoError(t, err)

		cert, err := pair.GetCert()
		require.NoError(t, err)

		for _, clock := range []struct {
			name     string
			behind   time.Duration
			accepted bool
		}{
			{name: "right", accepted: true},
			{name: "5 minutes behind", behind: 5 * time.Minute, accepted: true},
			{name: "14 minutes behind", behind: 14 * time.Minute, accepted: true},
			{name: "an hour behind", behind: time.Hour},
		} {
			t.Run(issuer.name+" certificate, clock "+clock.name, func(t *testing.T) {
				t.Parallel()

				_, err := cert.Verify(stdx509.VerifyOptions{
					Roots:       roots,
					CurrentTime: time.Now().Add(-clock.behind),
					KeyUsages:   []stdx509.ExtKeyUsage{stdx509.ExtKeyUsageAny},
				})
				if clock.accepted {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, "not yet valid")
				}
			})
		}
	}
}
