// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"io"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/siderolabs/talos/pkg/grpc/middleware/authz"
	"github.com/siderolabs/talos/pkg/machinery/api/common"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

// fakeMachineService answers the machine API calls nodeapi makes over machined's socket.
type fakeMachineService struct {
	machineapi.MachineServiceClient

	services []*machineapi.ServiceList
	members  []*machineapi.EtcdMembers
	reboots  []*machineapi.Reboot
	resets   []*machineapi.Reset
	upgrades []*machineapi.Upgrade
	logLines [][]byte
	err      error

	logsRequest *machineapi.LogsRequest
	logsCtx     context.Context //nolint:containedctx
}

func (f *fakeMachineService) ServiceList(context.Context, *emptypb.Empty, ...grpc.CallOption) (*machineapi.ServiceListResponse, error) {
	return &machineapi.ServiceListResponse{Messages: f.services}, f.err
}

func (f *fakeMachineService) EtcdMemberList(context.Context, *machineapi.EtcdMemberListRequest, ...grpc.CallOption) (*machineapi.EtcdMemberListResponse, error) {
	return &machineapi.EtcdMemberListResponse{Messages: f.members}, f.err
}

func (f *fakeMachineService) Reboot(context.Context, *machineapi.RebootRequest, ...grpc.CallOption) (*machineapi.RebootResponse, error) {
	return &machineapi.RebootResponse{Messages: f.reboots}, f.err
}

func (f *fakeMachineService) Reset(context.Context, *machineapi.ResetRequest, ...grpc.CallOption) (*machineapi.ResetResponse, error) {
	return &machineapi.ResetResponse{Messages: f.resets}, f.err
}

func (f *fakeMachineService) Upgrade(context.Context, *machineapi.UpgradeRequest, ...grpc.CallOption) (*machineapi.UpgradeResponse, error) {
	return &machineapi.UpgradeResponse{Messages: f.upgrades}, f.err
}

func (f *fakeMachineService) Logs(ctx context.Context, req *machineapi.LogsRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[common.Data], error) {
	f.logsRequest = req
	f.logsCtx = ctx

	if f.err != nil {
		return nil, f.err
	}

	return &fakeLogStream{ctx: ctx, lines: f.logLines}, nil
}

// fakeLogStream sends its lines and then ends, or ends early when its context is cancelled.
type fakeLogStream struct {
	grpc.ClientStream

	ctx   context.Context //nolint:containedctx
	lines [][]byte
}

// CloseSend ends the client's side of the stream, which client.ReadStream does right away.
func (s *fakeLogStream) CloseSend() error {
	return nil
}

func (s *fakeLogStream) Recv() (*common.Data, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}

	if len(s.lines) == 0 {
		return nil, io.EOF
	}

	line := s.lines[0]
	s.lines = s.lines[1:]

	return &common.Data{Bytes: line}, nil
}

func TestMachinedSocketActionsReturnTheActorOfTheFirstMessage(t *testing.T) {
	t.Parallel()

	fake := &fakeMachineService{
		reboots: []*machineapi.Reboot{{ActorId: "reboot-1"}, {ActorId: "reboot-2"}},
		resets:  []*machineapi.Reset{{ActorId: "reset-1"}},
	}
	m := &machinedSocket{ctx: t.Context(), machine: fake}

	actor, err := m.Reboot(t.Context(), &machineapi.RebootRequest{})
	require.NoError(t, err)
	assert.Equal(t, "reboot-1", actor)

	actor, err = m.Reset(t.Context(), &machineapi.ResetRequest{})
	require.NoError(t, err)
	assert.Equal(t, "reset-1", actor)
}

func TestMachinedSocketUpgradePullsTheInstallerBeforeAskingMachined(t *testing.T) {
	t.Parallel()

	var pulled []string

	fake := &fakeMachineService{upgrades: []*machineapi.Upgrade{{ActorId: "upgrade-1"}}}
	m := &machinedSocket{ctx: t.Context(), machine: fake, pull: func(_ context.Context, ref string) error {
		pulled = append(pulled, ref)

		return nil
	}}

	actor, err := m.Upgrade(t.Context(), &machineapi.UpgradeRequest{Image: "ghcr.io/heimdallos/installer:v1"})
	require.NoError(t, err)
	assert.Equal(t, "upgrade-1", actor)
	assert.Equal(t, []string{"ghcr.io/heimdallos/installer:v1"}, pulled)
}

func TestMachinedSocketUpgradeStopsWhenThePullFails(t *testing.T) {
	t.Parallel()

	missing := errors.New("not found")
	fake := &fakeMachineService{upgrades: []*machineapi.Upgrade{{ActorId: "upgrade-1"}}}
	m := &machinedSocket{ctx: t.Context(), machine: fake, pull: func(context.Context, string) error { return missing }}

	_, err := m.Upgrade(t.Context(), &machineapi.UpgradeRequest{Image: "ghcr.io/heimdallos/installer:missing"})
	assert.ErrorIs(t, err, missing)
}

func TestMachinedSocketWrapsTheErrorsOfMachined(t *testing.T) {
	t.Parallel()

	refused := errors.New("refused by machined")
	m := &machinedSocket{ctx: t.Context(), machine: &fakeMachineService{err: refused}}

	for name, call := range map[string]func() error{
		"reboot": func() error {
			_, err := m.Reboot(t.Context(), &machineapi.RebootRequest{})

			return err
		},
		"reset": func() error {
			_, err := m.Reset(t.Context(), &machineapi.ResetRequest{})

			return err
		},
		"upgrade": func() error {
			_, err := (&machinedSocket{
				ctx: t.Context(), machine: &fakeMachineService{err: refused},
				pull: func(context.Context, string) error { return nil },
			}).Upgrade(t.Context(), &machineapi.UpgradeRequest{})

			return err
		},
		"services": func() error {
			_, err := m.Services(t.Context())

			return err
		},
		"etcd members": func() error {
			_, err := m.EtcdMembers(t.Context())

			return err
		},
		"service log": func() error {
			_, err := m.ServiceLog("apid", false, -1)

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.ErrorIs(t, call(), refused)
		})
	}
}

func TestMachinedSocketServicesAreTheServicesOfTheNode(t *testing.T) {
	t.Parallel()

	services := []*machineapi.ServiceInfo{{Id: "apid"}, {Id: "kubelet"}}
	m := &machinedSocket{ctx: t.Context(), machine: &fakeMachineService{
		services: []*machineapi.ServiceList{{Services: services}},
	}}

	got, err := m.Services(t.Context())
	require.NoError(t, err)
	assert.Equal(t, services, got)

	empty := &machinedSocket{ctx: t.Context(), machine: &fakeMachineService{}}

	got, err = empty.Services(t.Context())
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestMachinedSocketEtcdMembersFailWithoutAMemberList(t *testing.T) {
	t.Parallel()

	m := &machinedSocket{ctx: t.Context(), machine: &fakeMachineService{}}

	_, err := m.EtcdMembers(t.Context())
	assert.ErrorContains(t, err, "no member list")
}

func TestMachinedSocketServiceLogReadsTheLogOfASystemService(t *testing.T) {
	t.Parallel()

	fake := &fakeMachineService{logLines: [][]byte{[]byte("first\n"), []byte("second\n")}}
	m := &machinedSocket{ctx: t.Context(), machine: fake}

	reader, err := m.ServiceLog("apid", true, 10)
	require.NoError(t, err)

	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, "first\nsecond\n", string(data))

	assert.Equal(t, constants.SystemContainerdNamespace, fake.logsRequest.GetNamespace())
	assert.Equal(t, machineapi.LogKind_LOG_KIND_SERVICE, fake.logsRequest.GetKind())
	assert.Equal(t, "apid", fake.logsRequest.GetId())
	assert.True(t, fake.logsRequest.GetFollow())
	assert.EqualValues(t, 10, fake.logsRequest.GetTailLines())

	require.NoError(t, reader.Close())
	assert.Error(t, fake.logsCtx.Err(), "closing the reader must end the stream from machined")
}

func TestLogTailLinesKeepsTheMeaningOfTheMachineAPI(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		in   int
		want int32
	}{
		{name: "negative means the whole log", in: -7, want: -1},
		{name: "zero lines", in: 0, want: 0},
		{name: "a tail", in: 100, want: 100},
		{name: "a tail beyond int32 is capped", in: math.MaxInt32 + 1, want: math.MaxInt32},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, logTailLines(tc.in))
		})
	}
}

func TestRoleInterceptorsSendTheRolesWithEveryCall(t *testing.T) {
	t.Parallel()

	roles := role.MakeSet(role.Admin)

	want := metadata.MD{}
	authz.SetMetadata(want, roles)

	// A caller's own metadata must survive next to the roles.
	ctx := metadata.AppendToOutgoingContext(t.Context(), "x-request-id", "42")

	assertSent := func(t *testing.T, ctx context.Context) {
		t.Helper()

		md, ok := metadata.FromOutgoingContext(ctx)
		require.True(t, ok, "the call must carry outgoing metadata")

		for key, values := range want {
			assert.Equal(t, values, md.Get(key))
		}

		assert.Equal(t, []string{"42"}, md.Get("x-request-id"))
	}

	t.Run("unary", func(t *testing.T) {
		t.Parallel()

		invoker := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
			assertSent(t, ctx)

			return nil
		}

		require.NoError(t, unaryWithRoles(roles)(ctx, "/machine.MachineService/Reboot", nil, nil, nil, invoker))
	})

	t.Run("stream", func(t *testing.T) {
		t.Parallel()

		streamer := func(ctx context.Context, _ *grpc.StreamDesc, _ *grpc.ClientConn, _ string, _ ...grpc.CallOption) (grpc.ClientStream, error) {
			assertSent(t, ctx)

			return nil, nil //nolint:nilnil
		}

		_, err := streamWithRoles(roles)(ctx, &grpc.StreamDesc{}, nil, "/machine.MachineService/Logs", streamer)
		require.NoError(t, err)
	})
}
