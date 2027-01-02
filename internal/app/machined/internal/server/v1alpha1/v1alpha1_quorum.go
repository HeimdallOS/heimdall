// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

import (
	"context"
	"errors"
	"slices"

	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siderolabs/talos/internal/app/machined/pkg/quorum"
	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime/v1alpha1/shutdown"
	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// quorumGuard knows if etcd can do without this node.
type quorumGuard interface {
	// Enter asks if the node may stop, and tells the other nodes about it.
	Enter(ctx context.Context, action quorum.Action) (*quorum.Hold, error)
	// Announce only tells the other nodes.
	Announce(ctx context.Context, action quorum.Action) *quorum.Hold
}

// stopRequest is a request which stops this node.
type stopRequest struct {
	// override tells the user how to go ahead anyway, or is empty when talosctl has no flag for it.
	override string
	action   quorum.Action
	// forced is set when the request itself says that the node must not care about etcd.
	forced bool
}

func rebootStop(in *machine.RebootRequest) stopRequest {
	return stopRequest{
		action:   quorum.Reboot,
		forced:   in.GetMode() == machine.RebootRequest_FORCE,
		override: `"talosctl reboot --mode force" reboots anyway, but it does not stop the pods first`,
	}
}

func shutdownStop(in *machine.ShutdownRequest) stopRequest {
	return stopRequest{
		action:   quorum.Shutdown,
		forced:   in.GetForce(),
		override: `"talosctl shutdown --force" shuts down anyway, but it does not drain the node first`,
	}
}

func upgradeStop(in *machine.UpgradeRequest) stopRequest {
	return stopRequest{
		action:   quorum.Upgrade,
		forced:   in.GetForce(),
		override: `"talosctl upgrade --legacy --force" upgrades anyway`,
	}
}

func resetStop(in *machine.ResetRequest) stopRequest {
	return stopRequest{
		action:   quorum.Reset(in.GetGraceful(), in.GetReboot() && keepsMember(in)),
		override: `"talosctl reset --force-quorum-loss" resets anyway, if talosctl is not older than the node`,
	}
}

func rollbackStop() stopRequest {
	return stopRequest{action: quorum.Rollback}
}

// memberPartitions hold what a node needs to come back as the same etcd member: the etcd data, which is
// a directory on EPHEMERAL unless it has a partition of its own, and the machine configuration. Without
// the configuration the node can wait for a person who applies it.
var memberPartitions = []string{constants.EphemeralPartitionLabel, constants.EtcdDataVolumeID, constants.StatePartitionLabel}

// keepsMember reports whether the node comes back as the same etcd member after the reset.
func keepsMember(in *machine.ResetRequest) bool {
	if in.GetMode() == machine.ResetRequest_USER_DISKS {
		return true
	}

	if len(in.GetSystemPartitionsToWipe()) == 0 {
		// everything goes
		return false
	}

	return !slices.ContainsFunc(in.GetSystemPartitionsToWipe(), func(spec *machine.ResetPartitionSpec) bool {
		return spec.GetWipe() && slices.Contains(memberPartitions, spec.GetLabel())
	})
}

// permitStop asks if this node may stop without taking the quorum away from etcd. The caller passes the
// hold to releaseIfNodeStays when the sequence which stops the node has ended.
func (s *Server) permitStop(ctx context.Context, req stopRequest) (*quorum.Hold, error) {
	if req.forced || client.QuorumLossAllowed(ctx) {
		s.Logger.Info("not counting the etcd members, as the request says", zap.String("action", req.action.Name))

		return s.quorum.Announce(ctx, req.action), nil
	}

	hold, err := s.quorum.Enter(ctx, req.action)
	if err == nil {
		return hold, nil
	}

	var refused *quorum.RefusedError

	if !errors.As(err, &refused) {
		return nil, err
	}

	s.Logger.Warn("the node does not stop, because etcd would lose its quorum", zap.Error(refused))

	return nil, req.refusal(refused)
}

// releaseIfNodeStays gives the permission back when the node stays up.
//
// A reboot or a shutdown which has failed takes the node down later, when the shutdown deadline passes.
// Until then the other nodes must not count on this one.
func releaseIfNodeStays(hold *quorum.Hold) {
	<-shutdown.Default().Stopped()

	hold.Release()
}

// refusal is the answer to the user when the node does not stop.
func (r stopRequest) refusal(cause *quorum.RefusedError) error {
	message := cause.Error()
	if r.override != "" {
		message += "; " + r.override
	}

	return status.Error(codes.FailedPrecondition, message)
}
