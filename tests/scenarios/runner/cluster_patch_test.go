// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/configpatcher"
)

func TestSchedulingPatchWithMultipleDocuments(t *testing.T) {
	opts := CreateOptions{WorkDir: t.TempDir()}
	args, err := appendSetupPatches(nil, opts)
	require.NoError(t, err)
	require.Len(t, args, 2)
	require.Equal(t, "--config-patch-control-plane", args[0])

	patches, err := configpatcher.LoadPatches(args[1:])
	require.NoError(t, err)

	for _, version := range []string{"v1.14", "v1.15"} {
		t.Run(version, func(t *testing.T) {
			base, err := os.ReadFile(filepath.Join("..", "..", "..", "pkg", "machinery", "config", "types", "v1alpha1", "testdata", "stability", version, "base-controlplane.yaml"))
			require.NoError(t, err)

			out, err := configpatcher.Apply(configpatcher.WithBytes(base), patches)
			require.NoError(t, err)

			data, err := out.Bytes()
			require.NoError(t, err)
			require.NotContains(t, string(data), "allowSchedulingOnControlPlanes")

			cfg, err := out.Config()
			require.NoError(t, err)
			require.NotContains(t, cfg.K8sNodeConfig().Taints(), "node-role.kubernetes.io/control-plane")
			require.Contains(t, cfg.K8sNodeConfig().Labels(), "node-role.kubernetes.io/control-plane")
		})
	}

	opts.Topology.Workers = 1
	args, err = appendSetupPatches(nil, opts)
	require.NoError(t, err)
	require.Empty(t, args)
}
