// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Two clusters with the same ID would share a series of backups, and one could delete the snapshots of the other.
func TestEveryRestoreIsAnotherCluster(t *testing.T) {
	opts := RestoreSnapshotOptions{Name: "cp-1", PeerURLs: []string{"https://10.5.0.2:2380"}}
	first, second := restoreConfig(opts), restoreConfig(opts)

	require.NotEmpty(t, first.InitialClusterToken)
	require.NotEqual(t, first.InitialClusterToken, second.InitialClusterToken)

	first.InitialClusterToken = second.InitialClusterToken
	require.Equal(t, first, second)
}
