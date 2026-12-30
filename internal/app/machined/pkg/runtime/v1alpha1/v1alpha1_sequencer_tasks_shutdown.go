// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package v1alpha1

import (
	"context"
	"fmt"
	"log"
	"strings"

	"golang.org/x/sys/unix"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime/v1alpha1/shutdown"
	"github.com/siderolabs/talos/pkg/kubernetes"
)

// ArmShutdownDeadline returns the task which starts the shutdown deadline: when the rest of the
// sequence takes longer than the timeout from the ShutdownConfig document, the node goes down
// without finishing it, see shutdown.Deadline.
//
// cmd is what the node does when the deadline passes: reboot, halt or power off.
func ArmShutdownDeadline(cmd int) runtime.TaskSetupFunc {
	return func(seq runtime.Sequence, _ any) (runtime.TaskExecutionFunc, string) {
		return func(ctx context.Context, _ *log.Logger, r runtime.Runtime) error {
			shutdown.Default().Arm(ctx, shutdown.ArmRequest{
				Sequence:             seq.String(),
				Timeout:              shutdown.Timeout(r.Config()),
				Cmd:                  cmd,
				KeepRunningOnFailure: seq == runtime.SequenceUpgrade,
				Events:               r.Events(),
			})

			return nil
		}, "armShutdownDeadline"
	}
}

// DisarmShutdownDeadline stops the shutdown deadline.
//
// An upgrade runs it before it writes the new version to the disk, which must not be interrupted.
func DisarmShutdownDeadline(runtime.Sequence, any) (runtime.TaskExecutionFunc, string) {
	return func(context.Context, *log.Logger, runtime.Runtime) error {
		if !shutdown.Default().Disarm("the upgrade is writing the new version to the disk") {
			return fmt.Errorf("cannot write the upgrade image after the shutdown deadline fired")
		}

		return nil
	}, "disarmShutdownDeadline"
}

// shutdownDeadlinePhase returns the phase which arms the shutdown deadline, to be put before the
// phases which stop the node.
//
// It is empty in container mode: the container runtime outside of the node bounds its shutdown.
func shutdownDeadlinePhase(r runtime.Runtime, cmd int) PhaseList {
	if r.State().Platform().Mode() == runtime.ModeContainer {
		return PhaseList{}
	}

	return PhaseList{}.Append("shutdownDeadline", ArmShutdownDeadline(cmd))
}

// probeKubernetesAPI checks that the Kubernetes API answers, reading the Node object of this node.
//
// Steps which need the Kubernetes API (draining the node) call it first, so that an unreachable API
// costs KubernetesAPIProbeTimeout instead of the whole limit of the step.
func probeKubernetesAPI(ctx context.Context, client *kubernetes.Client, nodename string) error {
	return shutdown.RunWithLimit(ctx, shutdown.KubernetesAPIProbeTimeout, func(ctx context.Context) error {
		if _, err := client.CoreV1().Nodes().Get(ctx, nodename, metav1.GetOptions{}); err != nil {
			return fmt.Errorf("the Kubernetes API did not return node %q: %w", nodename, err)
		}

		return nil
	})
}

// isNetworkOrBlockVolume reports whether a mount from /proc/self/mounts is a network filesystem or
// a filesystem on a block device, as opposed to a pseudo filesystem (tmpfs, overlay, proc, ...).
//
// Pod volumes of this kind (NFS, CephFS, Ceph RBD, iSCSI) can stay busy after the pods are killed,
// held by processes which wait for an unreachable server: they are detached lazily when a regular
// unmount fails, so that they do not block the shutdown.
func isNetworkOrBlockVolume(device, fstype string) bool {
	switch fstype {
	case "nfs", "nfs4", "cifs", "smb3", "ceph", "glusterfs", "9p", "lustre":
		return true
	}

	if strings.HasPrefix(fstype, "fuse.") {
		return true
	}

	return strings.HasPrefix(device, "/dev/")
}

// rebootCmd is what the node does when the deadline of the reboot or the upgrade passes.
//
// It is a plain restart, as a kexec might not be prepared yet.
const rebootCmd = unix.LINUX_REBOOT_CMD_RESTART
