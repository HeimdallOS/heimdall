// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s_test

import (
	_ "embed"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/config/types/k8s"
)

//go:embed testdata/kubemachinecaconfig.yaml
var expectedKubeMachineCAConfigDocument []byte

func kubeMachineCAConfig(namespaces ...string) *k8s.KubeMachineCAConfigV1Alpha1 {
	cfg := k8s.NewKubeMachineCAConfigV1Alpha1()
	cfg.MachineCAConfigMap.ConfigMapNamespaces = namespaces

	return cfg
}

func TestKubeMachineCAConfigMarshalStability(t *testing.T) {
	t.Parallel()

	marshaled, err := encoder.NewEncoder(kubeMachineCAConfig("monitoring", "observability"), encoder.WithComments(encoder.CommentsDisabled)).Encode()
	require.NoError(t, err)

	assert.Equal(t, string(expectedKubeMachineCAConfigDocument), string(marshaled))
}

func TestKubeMachineCAConfigUnmarshal(t *testing.T) {
	t.Parallel()

	provider, err := configloader.NewFromBytes(expectedKubeMachineCAConfigDocument)
	require.NoError(t, err)

	docs := provider.Documents()
	require.Len(t, docs, 1)

	assert.Equal(t, kubeMachineCAConfig("monitoring", "observability"), docs[0])
	assert.Equal(t, []string{"monitoring", "observability"}, provider.K8sMachineCAConfig().ConfigMapNamespaces())
}

func TestKubeMachineCAConfigClusterTrustBundle(t *testing.T) {
	t.Parallel()

	const document = "apiVersion: v1alpha1\nkind: KubeMachineCAConfig\nclusterTrustBundle: true\n"

	provider, err := configloader.NewFromBytes([]byte(document))
	require.NoError(t, err)

	assert.True(t, provider.K8sMachineCAConfig().ClusterTrustBundle())
	assert.Empty(t, provider.K8sMachineCAConfig().ConfigMapNamespaces())

	marshaled, err := encoder.NewEncoder(provider.Documents()[0], encoder.WithComments(encoder.CommentsDisabled)).Encode()
	require.NoError(t, err)
	assert.Equal(t, document, string(marshaled))

	assert.False(t, kubeMachineCAConfig("monitoring").ClusterTrustBundle())
}

func TestKubeMachineCAConfigNamespaces(t *testing.T) {
	t.Parallel()

	cfg := kubeMachineCAConfig("observability", "monitoring", "observability")

	assert.Equal(t, []string{"monitoring", "observability"}, cfg.ConfigMapNamespaces())
	assert.Equal(t, []string{"observability", "monitoring", "observability"}, cfg.MachineCAConfigMap.ConfigMapNamespaces)
}

func TestKubeMachineCAConfigValidate(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name       string
		namespaces []string

		clusterTrustBundle bool

		expectedError string
	}{
		{
			name:       "valid",
			namespaces: []string{"monitoring", "team-1"},
		},
		{
			name:       "duplicate",
			namespaces: []string{"monitoring", "monitoring"},
		},
		{
			name:          "nothing to publish",
			expectedError: "either .configMap.namespaces or .clusterTrustBundle must be set",
		},
		{
			name:               "only a trust bundle",
			clusterTrustBundle: true,
		},
		{
			name:       "invalid names",
			namespaces: []string{"", "Monitoring", "monitoring", "a.b", "-a"},
			expectedError: `invalid namespace "" in .configMap.namespaces
invalid namespace "Monitoring" in .configMap.namespaces
invalid namespace "a.b" in .configMap.namespaces
invalid namespace "-a" in .configMap.namespaces`,
		},
		{
			name:          "too long",
			namespaces:    []string{strings.Repeat("a", 63), strings.Repeat("b", 64)},
			expectedError: `invalid namespace "` + strings.Repeat("b", 64) + `" in .configMap.namespaces`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cfg := kubeMachineCAConfig(test.namespaces...)
			cfg.MachineCAClusterTrustBundle = &test.clusterTrustBundle

			warnings, err := cfg.Validate(validationMode{})
			assert.Empty(t, warnings)

			if test.expectedError != "" {
				assert.EqualError(t, err, test.expectedError)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
