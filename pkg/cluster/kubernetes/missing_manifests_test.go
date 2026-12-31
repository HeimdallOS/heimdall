// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubernetes

import (
	"testing"

	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

func TestCheckManifestsDownloaded(t *testing.T) {
	cloud := k8s.ExtraManifest{Priority: "30", Name: "https://example.org/cloud.yaml", URL: "https://user:secret@example.org/cloud.yaml"}
	extra := k8s.ExtraManifest{Priority: "99", Name: "https://example.org/extra.yaml", URL: "https://example.org/extra.yaml"}
	inline := k8s.ExtraManifest{Priority: "99", Name: "inline", InlineManifest: "kind: ConfigMap"}
	empty := k8s.ExtraManifest{Priority: "99", Name: "empty"}

	for _, tc := range []struct {
		name    string
		listed  []k8s.ExtraManifest
		present []string
		missing []string
	}{
		{"no extra manifests", nil, []string{"10-kube-proxy"}, nil},
		{"all are there", []k8s.ExtraManifest{cloud, extra, inline}, []string{"30-" + cloud.Name, "99-" + extra.Name, "99-inline"}, nil},
		{"an inline manifest without contents", []k8s.ExtraManifest{empty}, nil, nil},
		{"some were not downloaded", []k8s.ExtraManifest{cloud, extra, inline}, []string{"99-inline"}, []string{cloud.Name, extra.Name}},
		{"the ID of another group", []k8s.ExtraManifest{extra}, []string{"30-" + extra.Name}, []string{extra.Name}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := state.WrapCore(inmem.NewState())

			config := k8s.NewExtraManifestsConfig()
			config.TypedSpec().ExtraManifests = tc.listed
			require.NoError(t, st.Create(t.Context(), config))

			for _, id := range tc.present {
				require.NoError(t, st.Create(t.Context(), k8s.NewManifest(k8s.ControlPlaneNamespaceName, id)))
			}

			err := checkManifestsDownloaded(t.Context(), st)
			if tc.missing == nil {
				require.NoError(t, err)

				return
			}

			for _, name := range tc.missing {
				require.ErrorContains(t, err, name)
			}

			require.ErrorContains(t, err, "--manifests-no-prune")
			require.NotContains(t, err.Error(), "secret")
		})
	}
}

func TestCheckManifestsWithoutConfiguration(t *testing.T) {
	err := checkManifestsDownloaded(t.Context(), state.WrapCore(inmem.NewState()))

	require.ErrorContains(t, err, "which manifests the node needs")
}
