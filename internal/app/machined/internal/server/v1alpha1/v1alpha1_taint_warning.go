// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

import (
	"maps"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// workerTaintsWarning is returned with an applied configuration that changes the
// node taints of a worker.
const workerTaintsWarning = "the node taints changed, but a worker cannot change the taints of its own Node in Kubernetes: " +
	"the kubelet credential it uses is not allowed to (NodeRestriction). " +
	"Labels and annotations are applied now; the taints take effect when the node registers with Kubernetes again, " +
	"or set them now with kubectl taint using an administrator kubeconfig"

// workerTaintWarnings warns when a configuration changes the node taints of a
// worker that is already running with a configuration, because the node will
// apply its other changes and leave the taints as they are (HeimdallOS/heimdall#69).
func workerTaintWarnings(current, next config.Config) []string {
	if current == nil || next == nil || next.Machine() == nil || next.Machine().Type() != machine.TypeWorker {
		return nil
	}

	if maps.Equal(nodeTaints(current), nodeTaints(next)) {
		return nil
	}

	return []string{workerTaintsWarning}
}

func nodeTaints(cfg config.Config) map[string]string {
	if cfg.K8sNodeConfig() == nil {
		return nil
	}

	return cfg.K8sNodeConfig().Taints()
}
