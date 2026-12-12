// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package cluster_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"

	clusteradapter "github.com/siderolabs/talos/internal/app/machined/pkg/adapters/cluster"
	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
)

func TestIdentityGenerate(t *testing.T) {
	t.Parallel()

	var spec1, spec2 cluster.IdentitySpec

	require.NoError(t, clusteradapter.IdentitySpec(&spec1).Generate())
	require.NoError(t, clusteradapter.IdentitySpec(&spec2).Generate())

	assert.NotEqual(t, spec1, spec2)

	length := len(spec1.NodeID)

	assert.GreaterOrEqual(t, length, 43)
	assert.LessOrEqual(t, length, 45)

	assert.Equal(t, "heimdall", spec1.HostnamePrefix)
}

func TestIdentityHostnamePrefixSurvivesTheStateFile(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name     string
		file     string
		expected string
	}{
		{
			name:     "identity written by Talos or an earlier HeimdallOS build",
			file:     "nodeId: fGdOI05hVrx3YMagLo0Bwxa2Nm9BAswWm8XLeEj0aS4\n",
			expected: "talos",
		},
		{
			name:     "identity written by this build",
			file:     "nodeId: fGdOI05hVrx3YMagLo0Bwxa2Nm9BAswWm8XLeEj0aS4\nhostnamePrefix: heimdall\n",
			expected: "heimdall",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var spec cluster.IdentitySpec

			require.NoError(t, yaml.Unmarshal([]byte(test.file), &spec))
			assert.Equal(t, test.expected, clusteradapter.IdentitySpec(&spec).HostnamePrefix())
		})
	}
}

func TestIdentityWritesTheHostnamePrefix(t *testing.T) {
	t.Parallel()

	var spec cluster.IdentitySpec

	require.NoError(t, clusteradapter.IdentitySpec(&spec).Generate())

	out, err := yaml.Marshal(&spec)
	require.NoError(t, err)

	assert.Contains(t, string(out), "hostnamePrefix: heimdall\n")
}

func TestIdentityConvertMachineID(t *testing.T) {
	t.Parallel()

	spec := cluster.IdentitySpec{
		NodeID: "sou7yy34ykX3n373Zw1DXKb8zD7UnyKT6HT3QDsGH6L",
	}

	machineID, err := clusteradapter.IdentitySpec(&spec).ConvertMachineID()
	require.NoError(t, err)

	assert.Equal(t, "be871ac0d0dd31fa4caca753b0f3f1b2", string(machineID))
}
