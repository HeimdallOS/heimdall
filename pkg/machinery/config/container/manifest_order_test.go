// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package container_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
)

func TestManifestOrderNamesExactlyOneManifest(t *testing.T) {
	t.Parallel()

	const manifests = `version: v1alpha1
machine:
  type: controlplane
cluster:
  extraManifests:
    - https://example.org/extra.yaml
  inlineManifests:
    - name: from-the-main-document
      contents: ""
    - name: twice
      contents: ""
---
apiVersion: v1alpha1
kind: KubeExternalManifestConfig
name: external
url: https://example.org/external.yaml
---
apiVersion: v1alpha1
kind: KubeInlineManifestConfig
name: inline
manifest: ""
---
apiVersion: v1alpha1
kind: KubeInlineManifestConfig
name: twice
manifest: ""
---
apiVersion: v1alpha1
kind: KubeManifestOrderConfig
manifests:
`

	const unknown = "use the name of a KubeExternalManifestConfig, a KubeInlineManifestConfig or an entry of .cluster.inlineManifests"

	for _, test := range []struct {
		name     string
		order    []string
		expected string
	}{
		{
			name:  "one manifest of every kind",
			order: []string{"inline", "from-the-main-document", "external"},
		},
		{
			name:     "no such manifest",
			order:    []string{"inline", "missing"},
			expected: `KubeManifestOrderConfig: there is no manifest named "missing", ` + unknown,
		},
		{
			name:     "the URL of an extra manifest",
			order:    []string{"https://example.org/extra.yaml"},
			expected: `KubeManifestOrderConfig: there is no manifest named "https://example.org/extra.yaml", ` + unknown,
		},
		{
			name:     "two manifests with one name",
			order:    []string{"twice"},
			expected: `KubeManifestOrderConfig: 2 manifests are named "twice", give each its own name`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := configloader.NewFromBytes([]byte(manifests + "  - " + strings.Join(test.order, "\n  - ") + "\n"))
			require.NoError(t, err)

			_, err = cfg.ValidateAsClient(validationMode{})

			if test.expected == "" {
				require.NotContains(t, fmt.Sprint(err), "KubeManifestOrderConfig")
			} else {
				require.ErrorContains(t, err, test.expected)
			}
		})
	}
}

func TestManifestOrderIsRefusedOnWorkers(t *testing.T) {
	t.Parallel()

	cfg, err := configloader.NewFromBytes([]byte(`version: v1alpha1
machine:
  type: worker
---
apiVersion: v1alpha1
kind: KubeInlineManifestConfig
name: operator
manifest: ""
---
apiVersion: v1alpha1
kind: KubeManifestOrderConfig
manifests: [operator]
`))
	require.NoError(t, err)

	_, err = cfg.ValidateAsClient(validationMode{})
	require.ErrorContains(t, err, "the following document kinds are only allowed on control plane machines: [KubeManifestOrderConfig]")
}
