// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package container_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
)

func TestValidateManifestOrder(t *testing.T) {
	t.Parallel()

	const (
		inlineDocument = `---
apiVersion: v1alpha1
kind: KubeInlineManifestConfig
name: crds
manifest: "kind: CustomResourceDefinition"
`
		externalDocument = `---
apiVersion: v1alpha1
kind: KubeExternalManifestConfig
name: operator
url: https://example.com/operator.yaml
`
	)

	for _, test := range []struct {
		name          string
		config        string
		order         string
		expectedError string
	}{
		{
			name:   "accepts names of inline and external manifest documents",
			config: inlineDocument + externalDocument,
			order:  "[operator, crds]",
		},
		{
			name:   "accepts the name of an entry of .cluster.inlineManifests",
			config: "version: v1alpha1\ncluster:\n  inlineManifests:\n    - name: legacy\n      contents: 'kind: A'\n",
			order:  "[legacy]",
		},
		{
			name:          "refuses a name that belongs to no manifest",
			config:        inlineDocument,
			order:         "[crds, operator]",
			expectedError: `KubeManifestOrderConfig: manifest "operator" is not defined: add a KubeInlineManifestConfig or KubeExternalManifestConfig document with this name, or remove it from .manifests`,
		},
		{
			name:          "refuses a URL of .cluster.extraManifests",
			config:        "version: v1alpha1\ncluster:\n  extraManifests: [https://example.com/a.yaml]\n",
			order:         "[https://example.com/a.yaml]",
			expectedError: `manifest "https://example.com/a.yaml" is not defined`,
		},
		{
			name: "refuses a name that belongs to two manifests",
			config: "version: v1alpha1\ncluster:\n  inlineManifests:\n    - name: crds\n      contents: 'kind: B'\n" +
				inlineDocument,
			order:         "[crds]",
			expectedError: `KubeManifestOrderConfig: 2 manifests have the name "crds": rename all but one of them`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := configloader.NewFromBytes([]byte(test.config +
				"---\napiVersion: v1alpha1\nkind: KubeManifestOrderConfig\nmanifests: " + test.order + "\n"))
			require.NoError(t, err)

			_, err = cfg.ValidateAsClient(validationMode{})

			if test.expectedError == "" {
				assert.NotContains(t, errorText(err), "KubeManifestOrderConfig")
			} else {
				assert.ErrorContains(t, err, test.expectedError)
			}
		})
	}
}

// The order lives in a document of its own: the v1alpha1 format stays the one of Talos, which refuses
// fields it does not know.
func TestV1Alpha1HasNoManifestOrderField(t *testing.T) {
	t.Parallel()

	_, err := configloader.NewFromBytes([]byte("version: v1alpha1\ncluster:\n  orderedManifests: true\n"))
	require.ErrorContains(t, err, `unknown keys found during decoding:`)
	require.ErrorContains(t, err, `orderedManifests`)
}

// errorText returns the message of an error, or nothing for no error: a v1alpha1 document without a
// machine section has errors which this test does not look at.
func errorText(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}
