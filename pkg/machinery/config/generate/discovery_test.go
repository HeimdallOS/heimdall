// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package generate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/generate"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

func TestInClusterDiscoveryEndpoint(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		clusterEndpoint string
		expected        string
	}{
		{clusterEndpoint: "https://10.5.0.50:6443", expected: "https://10.5.0.50:3000/"},
		{clusterEndpoint: "https://cluster.example.com:6443", expected: "https://cluster.example.com:3000/"},
		{clusterEndpoint: "https://cluster.example.com", expected: "https://cluster.example.com:3000/"},
		{clusterEndpoint: "https://[2001:db8::10]:6443", expected: "https://[2001:db8::10]:3000/"},
		{clusterEndpoint: "cluster.example.com", expected: "https://cluster.example.com:3000/"},
		{clusterEndpoint: "10.5.0.50:6443", expected: "https://10.5.0.50:3000/"},
	} {
		t.Run(test.clusterEndpoint, func(t *testing.T) {
			t.Parallel()

			endpoint, err := generate.InClusterDiscoveryEndpoint(test.clusterEndpoint)
			require.NoError(t, err)

			assert.Equal(t, test.expected, endpoint.String())
		})
	}
}

func TestInClusterDiscoveryEndpointWithoutHost(t *testing.T) {
	t.Parallel()

	_, err := generate.InClusterDiscoveryEndpoint("https://:6443")
	assert.ErrorContains(t, err, "has no host")
}

func TestConfigWithoutKubernetesNeedsNoDiscoveryEndpoint(t *testing.T) {
	t.Parallel()

	for _, contract := range []*config.VersionContract{
		config.TalosVersionCurrent.DisableKubernetes(),
		config.TalosVersionCurrent.DisableKubernetes().DisableEtcd(),
	} {
		input, err := generate.NewInput("bare", "", constants.DefaultKubernetesVersion,
			generate.WithVersionContract(contract))
		require.NoError(t, err)

		for _, machineType := range []machine.Type{machine.TypeControlPlane, machine.TypeWorker} {
			_, err = input.Config(machineType)
			require.NoError(t, err)
		}
	}
}
