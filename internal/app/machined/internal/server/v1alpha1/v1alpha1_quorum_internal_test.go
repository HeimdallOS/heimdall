// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/siderolabs/talos/internal/app/machined/pkg/quorum"
	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

func wipe(labels ...string) []*machine.ResetPartitionSpec {
	specs := make([]*machine.ResetPartitionSpec, 0, len(labels))

	for _, label := range labels {
		specs = append(specs, &machine.ResetPartitionSpec{Label: label, Wipe: true})
	}

	return specs
}

func TestResetStop(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		request *machine.ResetRequest
		leaves  bool
		returns bool
	}{
		{
			name:    "a graceful reset leaves etcd",
			request: &machine.ResetRequest{Graceful: true, Reboot: true},
			leaves:  true,
		},
		{
			name:    "a reset of the whole disk loses the etcd data",
			request: &machine.ResetRequest{Reboot: true},
		},
		{
			name:    "a reset of EPHEMERAL loses the etcd data",
			request: &machine.ResetRequest{Reboot: true, SystemPartitionsToWipe: wipe(constants.StatePartitionLabel, constants.EphemeralPartitionLabel)},
		},
		{
			name:    "a reset of the etcd partition loses the etcd data",
			request: &machine.ResetRequest{Reboot: true, SystemPartitionsToWipe: wipe(constants.EtcdDataVolumeID)},
		},
		{
			name:    "a reset of STATE loses the machine configuration",
			request: &machine.ResetRequest{Reboot: true, SystemPartitionsToWipe: wipe(constants.StatePartitionLabel)},
		},
		{
			name:    "a reset of META keeps the member",
			request: &machine.ResetRequest{Reboot: true, SystemPartitionsToWipe: wipe(constants.MetaPartitionLabel)},
			returns: true,
		},
		{
			name:    "a reset of user disks keeps the member",
			request: &machine.ResetRequest{Reboot: true, Mode: machine.ResetRequest_USER_DISKS},
			returns: true,
		},
		{
			name:    "a node which halts after the reset does not come back",
			request: &machine.ResetRequest{Mode: machine.ResetRequest_USER_DISKS},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			action := resetStop(tc.request).action

			assert.Equal(t, tc.leaves, action.Leaves, "leaves etcd")
			assert.Equal(t, tc.returns, action.Returns, "returns as the same member")
		})
	}
}

// fakeGuard refuses every node which asks.
type fakeGuard struct {
	announced []string
}

func (g *fakeGuard) Enter(_ context.Context, action quorum.Action) (*quorum.Hold, error) {
	return nil, &quorum.RefusedError{Action: action.Name, Reason: "etcd has 2 voting members"}
}

func (g *fakeGuard) Announce(_ context.Context, action quorum.Action) *quorum.Hold {
	g.announced = append(g.announced, action.Name)

	return &quorum.Hold{}
}

func TestNodeStopsWithoutACountWhenTheRequestSaysSo(t *testing.T) {
	t.Parallel()

	guard := &fakeGuard{}
	server := &Server{Logger: zap.NewNop(), quorum: guard}

	_, err := server.permitStop(t.Context(), rebootStop(&machine.RebootRequest{}))
	require.Equal(t, codes.FailedPrecondition, status.Code(err))

	allowed, ok := metadata.FromOutgoingContext(client.WithQuorumLossAllowed(t.Context()))
	require.True(t, ok)

	_, err = server.permitStop(metadata.NewIncomingContext(t.Context(), allowed), rollbackStop())
	require.NoError(t, err)

	for _, forced := range []stopRequest{
		rebootStop(&machine.RebootRequest{Mode: machine.RebootRequest_FORCE}),
		shutdownStop(&machine.ShutdownRequest{Force: true}),
		upgradeStop(&machine.UpgradeRequest{Force: true}),
	} {
		_, err = server.permitStop(t.Context(), forced)
		require.NoError(t, err)
	}

	assert.Equal(t, []string{"roll back", "reboot", "shut down", "upgrade"}, guard.announced, "the other nodes have to know")
}

func TestRefusalSaysHowToGoAhead(t *testing.T) {
	t.Parallel()

	err := shutdownStop(&machine.ShutdownRequest{}).refusal(&quorum.RefusedError{Action: "shut down", Reason: "etcd has 2 voting members"})

	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.ErrorContains(t, err, `refusing to shut down: etcd has 2 voting members; "talosctl shutdown --force" shuts down anyway`)

	reason, marked := client.QuorumLossReason(err)
	assert.True(t, marked, "nodeapi tells this refusal from others by its mark")
	assert.Equal(t, "refusing to shut down: etcd has 2 voting members", reason, "the talosctl flag does not help in kubectl")
}
