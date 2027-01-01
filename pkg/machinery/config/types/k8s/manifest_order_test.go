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
	cfg.OrderedManifests = names

	return cfg
}

func TestKubeManifestOrderConfigMarshalStability(t *testing.T) {
	t.Parallel()

	marshaled, err := encoder.NewEncoder(
		kubeManifestOrderConfig("cilium-crds", "cilium", "network-policies"),
		encoder.WithComments(encoder.CommentsDisabled),
	).Encode()
	require.NoError(t, err)

	assert.Equal(t, string(expectedKubeManifestOrderConfigDocument), string(marshaled))
}

func TestKubeManifestOrderConfigUnmarshal(t *testing.T) {
	t.Parallel()

	provider, err := configloader.NewFromBytes(expectedKubeManifestOrderConfigDocument)
	require.NoError(t, err)

	docs := provider.Documents()
	require.Len(t, docs, 1)

	assert.Equal(t, kubeManifestOrderConfig("cilium-crds", "cilium", "network-policies"), docs[0])
	assert.Equal(t, []string{"cilium-crds", "cilium", "network-policies"}, provider.K8sManifestOrderConfig().Manifests())
}

func TestKubeManifestOrderConfigIsAbsentByDefault(t *testing.T) {
	t.Parallel()

	provider, err := configloader.NewFromBytes([]byte("apiVersion: v1alpha1\nkind: KubeInlineManifestConfig\nname: a\nmanifest: 'kind: A'\n"))
	require.NoError(t, err)

	assert.Nil(t, provider.K8sManifestOrderConfig())
}

func TestKubeManifestOrderConfigValidate(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name          string
		manifests     []string
		expectedError string
	}{
		{
			name:      "accepts a list of distinct names",
			manifests: []string{"crds", "operator"},
		},
		{
			name:          "refuses an empty list",
			expectedError: ".manifests must list at least one manifest name",
		},
		{
			name:          "refuses an empty name",
			manifests:     []string{"crds", ""},
			expectedError: ".manifests contains an empty name",
		},
		{
			name:          "refuses a name listed twice",
			manifests:     []string{"crds", "operator", "crds"},
			expectedError: `manifest "crds" is listed more than once in .manifests, list it once`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			warnings, err := kubeManifestOrderConfig(test.manifests...).Validate(validationMode{})
			assert.Empty(t, warnings)

			if test.expectedError == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, test.expectedError)
			}
		})
	}
}

func TestKubeManifestOrderConfigPatchReplacesTheList(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name     string
		patch    string
		expected []string
	}{
		{
			name:     "a patch with a new list replaces the old one",
			patch:    "apiVersion: v1alpha1\nkind: KubeManifestOrderConfig\nmanifests: [operator, crds]\n",
			expected: []string{"operator", "crds"},
		},
		{
			name:     "the same patch applied again changes nothing",
			patch:    string(expectedKubeManifestOrderConfigDocument),
			expected: []string{"cilium-crds", "cilium", "network-policies"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			patches, err := configpatcher.LoadPatches([]string{test.patch})
			require.NoError(t, err)

			result, err := configpatcher.Apply(configpatcher.WithBytes(expectedKubeManifestOrderConfigDocument), patches)
			require.NoError(t, err)

			cfg, err := result.Config()
			require.NoError(t, err)

			assert.Equal(t, test.expected, cfg.K8sManifestOrderConfig().Manifests())
		})
	}
}
