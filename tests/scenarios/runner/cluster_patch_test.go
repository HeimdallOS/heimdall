// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/configpatcher"
)

func TestSchedulingPatchWithMultipleDocuments(t *testing.T) {
	opts := CreateOptions{WorkDir: t.TempDir()}
	args, err := appendSetupPatches(nil, opts)
	require.NoError(t, err)
	require.Len(t, args, 2)
	require.Equal(t, "--config-patch", args[0])

	patches, err := configpatcher.LoadPatches(args[1:])
	require.NoError(t, err)

	base := []byte(`version: v1alpha1
cluster:
  allowSchedulingOnControlPlanes: false
---
apiVersion: v1alpha1
kind: DummyLinkConfig
name: patch-a
`)
	out, err := configpatcher.Apply(configpatcher.WithBytes(base), patches)
	require.NoError(t, err)

	data, err := out.Bytes()
	require.NoError(t, err)
	require.Contains(t, string(data), "allowSchedulingOnControlPlanes: true")
	require.Contains(t, string(data), "name: patch-a")

	opts.Topology.Workers = 1
	args, err = appendSetupPatches(nil, opts)
	require.NoError(t, err)
	require.Empty(t, args)
}
