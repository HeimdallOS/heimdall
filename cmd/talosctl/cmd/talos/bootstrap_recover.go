// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"fmt"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	"github.com/siderolabs/talos/internal/pkg/etcdbackup"
	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
)

// warnAboutOtherCluster prints a warning if the snapshot comes from another cluster than the node. It is
// not an error, because a snapshot can also serve to copy a cluster.
func warnAboutOtherCluster(ctx context.Context, resources state.State, source string) {
	_, key, err := etcdbackup.SnapshotLocation(source)
	if err != nil {
		return // Restore refuses the source
	}

	info, err := safe.StateGetByID[*cluster.Info](ctx, resources, cluster.InfoID)
	if err != nil {
		safeout.Warningf("cannot compare the cluster of the snapshot with that of the node: %s", err)

		return
	}

	if warning := otherClusterWarning(key, info.TypedSpec().ClusterID); warning != "" {
		safeout.Warningf("%s", warning)
	}
}

func otherClusterWarning(key, nodeClusterID string) string {
	snapshotClusterID, err := etcdbackup.SnapshotClusterID(key)

	switch {
	case err != nil:
		return fmt.Sprintf("cannot tell which cluster the snapshot comes from: %s", err)
	case nodeClusterID == "":
		return fmt.Sprintf("the snapshot comes from the cluster %q, and the node has no cluster ID to compare it with", snapshotClusterID)
	case snapshotClusterID != nodeClusterID:
		return fmt.Sprintf("the snapshot comes from the cluster %q, but the node belongs to the cluster %q: "+
			"the node gets all objects and secrets of the other cluster", snapshotClusterID, nodeClusterID)
	}

	return ""
}
