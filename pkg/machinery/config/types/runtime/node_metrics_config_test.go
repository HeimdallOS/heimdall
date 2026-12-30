// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime_test

import (
	_ "embed"
	"net/netip"
	"testing"

	"github.com/siderolabs/crypto/x509"
	"github.com/siderolabs/gen/xslices"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/config/configpatcher"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/config/types/meta"
	"github.com/siderolabs/talos/pkg/machinery/config/types/runtime"
)

//go:embed testdata/nodemetricsconfig.yaml
var expectedNodeMetricsConfigDocument []byte

func nodeMetricsConfig(listen, allowed []string) *runtime.NodeMetricsConfigV1Alpha1 {
	cfg := runtime.NewNodeMetricsConfigV1Alpha1()

	cfg.MetricsListenAddresses = xslices.Map(listen, func(s string) meta.AddrPort {
		return meta.AddrPort{AddrPort: netip.MustParseAddrPort(s)}
	})
	cfg.MetricsAllowedSubnets = xslices.Map(allowed, func(s string) meta.Prefix {
		return meta.Prefix{Prefix: netip.MustParsePrefix(s)}
	})

	return cfg
}

func TestNodeMetricsConfigMarshalStability(t *testing.T) {
	t.Parallel()

	cfg := nodeMetricsConfig([]string{"10.0.0.5:9100", "[fd00::5]:9100"}, []string{"10.0.0.0/8", "fd00::/8"})

	marshaled, err := encoder.NewEncoder(cfg, encoder.WithComments(encoder.CommentsDisabled)).Encode()
	require.NoError(t, err)

	assert.Equal(t, string(expectedNodeMetricsConfigDocument), string(marshaled))
}

func TestNodeMetricsConfigLoad(t *testing.T) {
	t.Parallel()

	provider, err := configloader.NewFromBytes(expectedNodeMetricsConfigDocument)
	require.NoError(t, err)

	cfg := provider.NodeMetricsConfig()
	require.NotNil(t, cfg)

	assert.Equal(t, []netip.AddrPort{netip.MustParseAddrPort("10.0.0.5:9100"), netip.MustParseAddrPort("[fd00::5]:9100")}, cfg.ListenAddresses())
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fd00::/8")}, cfg.AllowedSubnets())
}

// TestNodeMetricsConfigPatch checks that a patch can take a subnet away.
func TestNodeMetricsConfigPatch(t *testing.T) {
	t.Parallel()

	provider, err := configloader.NewFromBytes(expectedNodeMetricsConfigDocument)
	require.NoError(t, err)

	patch, err := configpatcher.LoadPatch([]byte("apiVersion: v1alpha1\nkind: NodeMetricsConfig\nallowedSubnets: [192.0.2.0/24]\n"))
	require.NoError(t, err)

	patched, err := configpatcher.Apply(configpatcher.WithConfig(provider), []configpatcher.Patch{patch})
	require.NoError(t, err)

	result, err := patched.Config()
	require.NoError(t, err)

	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}, result.NodeMetricsConfig().AllowedSubnets())
	assert.Len(t, result.NodeMetricsConfig().ListenAddresses(), 2)
}

func TestNodeMetricsConfigValidate(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		listen  []string
		allowed []string

		expectedError    string
		expectedWarnings []string
	}{
		{
			name:    "valid",
			listen:  []string{"10.0.0.5:9100", "[::1]:9100", "0.0.0.0:9101", "10.0.0.5:1024"},
			allowed: []string{"10.0.0.0/8", "fd00::/8", "192.0.2.1/32"},
		},
		{
			name: "empty",
			expectedError: "listenAddresses: add at least one address with a port, such as 0.0.0.0:9100\n" +
				"allowedSubnets: add at least one subnet, such as 10.0.0.0/8",
		},
		{
			name:          "no port",
			listen:        []string{"10.0.0.5:0"},
			allowed:       []string{"10.0.0.0/8"},
			expectedError: "listenAddresses: \"10.0.0.5:0\" needs an address and a port, such as 0.0.0.0:9100",
		},
		{
			name:          "duplicate",
			listen:        []string{"10.0.0.5:9100", "10.0.0.5:9100"},
			allowed:       []string{"10.0.0.0/8"},
			expectedError: "listenAddresses: 10.0.0.5:9100 is listed twice",
		},
		{
			name:          "duplicate as a mapped address",
			listen:        []string{"10.0.0.5:9100", "[::ffff:10.0.0.5]:9100"},
			allowed:       []string{"10.0.0.0/8"},
			expectedError: "listenAddresses: [::ffff:10.0.0.5]:9100 is listed twice",
		},
		{
			name:          "all addresses twice",
			listen:        []string{"0.0.0.0:9100", "[::]:9100"},
			allowed:       []string{"10.0.0.0/8"},
			expectedError: "listenAddresses: 0.0.0.0:9100 and [::]:9100 overlap, [::]:9100 alone serves all IPv4 and IPv6 addresses",
		},
		{
			name:          "all addresses and one of them",
			listen:        []string{"10.0.0.5:9100", "[::]:9100"},
			allowed:       []string{"10.0.0.0/8"},
			expectedError: "listenAddresses: 10.0.0.5:9100 and [::]:9100 overlap, [::]:9100 alone serves all IPv4 and IPv6 addresses",
		},
		{
			name:          "all addresses and one of the other IP version",
			listen:        []string{"0.0.0.0:9200", "[fd00::5]:9200"},
			allowed:       []string{"10.0.0.0/8"},
			expectedError: "listenAddresses: 0.0.0.0:9200 and [fd00::5]:9200 overlap, [::]:9200 alone serves all IPv4 and IPv6 addresses",
		},
		{
			name:          "privileged port",
			listen:        []string{"0.0.0.0:1023"},
			allowed:       []string{"10.0.0.0/8"},
			expectedError: "listenAddresses: the port of 0.0.0.0:1023 must be 1024 or higher, because the server runs without privileges",
		},
		{
			name:          "host bits",
			listen:        []string{"0.0.0.0:9100"},
			allowed:       []string{"10.1.2.3/8"},
			expectedError: "allowedSubnets: 10.1.2.3/8 has bits set after the prefix, use 10.0.0.0/8",
		},
		{
			name:          "mapped",
			listen:        []string{"0.0.0.0:9100"},
			allowed:       []string{"::ffff:10.0.0.0/104"},
			expectedError: "allowedSubnets: write ::ffff:10.0.0.0/104 as an IPv4 subnet",
		},
		{
			name:             "everyone",
			listen:           []string{"0.0.0.0:9100"},
			allowed:          []string{"0.0.0.0/0"},
			expectedWarnings: []string{"allowedSubnets: 0.0.0.0/0 lets every address read the metrics of the node"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			warnings, err := nodeMetricsConfig(test.listen, test.allowed).Validate(validationMode{})

			assert.Equal(t, test.expectedWarnings, warnings)

			if test.expectedError != "" {
				require.EqualError(t, err, test.expectedError)

				return
			}

			require.NoError(t, err)
		})
	}
}

func TestNodeMetricsConfigTLS(t *testing.T) {
	t.Parallel()

	const base = "apiVersion: v1alpha1\nkind: NodeMetricsConfig\nlistenAddresses: ['0.0.0.0:9100']\nallowedSubnets: [10.0.0.0/8]\n"

	provider, err := configloader.NewFromBytes([]byte(base))
	require.NoError(t, err)
	assert.False(t, provider.NodeMetricsConfig().TLSEnabled())

	// an empty section is enough, and it survives a round trip
	provider, err = configloader.NewFromBytes([]byte(base + "tls: {}\n"))
	require.NoError(t, err)

	encoded, err := provider.Bytes()
	require.NoError(t, err)

	provider, err = configloader.NewFromBytes(encoded)
	require.NoError(t, err)
	assert.True(t, provider.NodeMetricsConfig().TLSEnabled())
	assert.Empty(t, provider.NodeMetricsConfig().ClientCA())

	ca, err := x509.NewSelfSignedCertificateAuthority(x509.ECDSA(true))
	require.NoError(t, err)

	leaf, err := x509.NewKeyPair(ca, x509.CommonName("prometheus"))
	require.NoError(t, err)

	leafPEM := x509.NewCertificateAndKeyFromKeyPair(leaf)

	for _, test := range []struct {
		name          string
		clientCA      string
		expectedError string
	}{
		{name: "CA", clientCA: string(ca.CrtPEM)},
		{name: "bundle", clientCA: string(ca.CrtPEM) + string(ca.CrtPEM)},
		{name: "garbage", clientCA: "prometheus", expectedError: "tls.clientCA: no PEM blocks found"},
		{name: "key", clientCA: string(ca.CrtPEM) + string(ca.KeyPEM), expectedError: "tls.clientCA: unexpected PEM block type"},
		{name: "leaf", clientCA: string(leafPEM.Crt), expectedError: "tls.clientCA: \"CN=prometheus\" is not a CA certificate"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cfg := nodeMetricsConfig([]string{"0.0.0.0:9100"}, []string{"10.0.0.0/8"})
			cfg.MetricsTLS = &runtime.NodeMetricsTLSConfig{TLSClientCA: test.clientCA}

			_, err := cfg.Validate(validationMode{})

			if test.expectedError != "" {
				require.ErrorContains(t, err, test.expectedError)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, test.clientCA, cfg.ClientCA())
		})
	}
}
