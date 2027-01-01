// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s_test

import (
	_ "embed"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/config/configpatcher"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/config/types/k8s"
)

//go:embed testdata/kubemanifestorderconfig.yaml
var expectedKubeManifestOrderConfigDocument []byte

func kubeManifestOrderConfig(names ...string) *k8s.KubeManifestOrderConfigV1Alpha1 {
	cfg := k8s.NewKubeManifestOrderConfigV1Alpha1()
	cfg.ManifestNames = names

	return cfg
}

func TestKubeManifestOrderConfigMarshalStability(t *testing.T) {
	t.Parallel()

	marshaled, err := encoder.NewEncoder(kubeManifestOrderConfig("definitions", "operator"), encoder.WithComments(encoder.CommentsDisabled)).Encode()
	require.NoError(t, err)

	assert.Equal(t, string(expectedKubeManifestOrderConfigDocument), string(marshaled))
}

func TestKubeManifestOrderConfigUnmarshal(t *testing.T) {
	t.Parallel()

	provider, err := configloader.NewFromBytes(expectedKubeManifestOrderConfigDocument)
	require.NoError(t, err)

	docs := provider.Documents()
	require.Len(t, docs, 1)

	assert.Equal(t, kubeManifestOrderConfig("definitions", "operator"), docs[0])
	assert.Equal(t, []string{"definitions", "operator"}, provider.K8sManifestOrderConfig().ManifestOrder())
}

// Appending would put a name from the patch at the end, where it may not belong, and repeat the names
// if the same patch is applied twice.
func TestKubeManifestOrderConfigPatchReplacesTheList(t *testing.T) {
	t.Parallel()

	patches, err := configpatcher.LoadPatches([]string{"apiVersion: v1alpha1\nkind: KubeManifestOrderConfig\nmanifests: [namespaces, definitions, operator]\n"})
	require.NoError(t, err)

	input := configpatcher.WithBytes(expectedKubeManifestOrderConfigDocument)

	for range 2 {
		output, err := configpatcher.Apply(input, patches)
		require.NoError(t, err)

		cfg, err := output.Config()
		require.NoError(t, err)
		assert.Equal(t, []string{"namespaces", "definitions", "operator"}, cfg.K8sManifestOrderConfig().ManifestOrder())

		input = configpatcher.WithConfig(cfg)
	}
}

func TestKubeManifestOrderConfigValidate(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name          string
		names         []string
		expectedError string
	}{
		{
			name:  "valid",
			names: []string{"definitions", "operator"},
		},
		{
			name:          "empty",
			expectedError: ".manifests must name at least one manifest",
		},
		{
			name:          "the same name twice",
			names:         []string{"operator", "definitions", "operator"},
			expectedError: `manifest "operator" is in .manifests more than once`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			warnings, err := kubeManifestOrderConfig(test.names...).Validate(validationMode{})
			assert.Empty(t, warnings)

			if test.expectedError == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, test.expectedError)
			}
		})
	}
}
