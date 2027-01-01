// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/siderolabs/talos/pkg/grpc/middleware/authz"
	"github.com/siderolabs/talos/pkg/machinery/api/common"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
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

	upgradeCalls int
	alarmDisarms []*machineapi.EtcdAlarmDisarm
	forfeit      *machineapi.EtcdForfeitLeadership
	logsRequest  *machineapi.LogsRequest
	logsCtx      context.Context //nolint:containedctx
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
	f.upgradeCalls++

	return &machineapi.UpgradeResponse{Messages: f.upgrades}, f.err
}

func (f *fakeMachineService) Logs(ctx context.Context, req *machineapi.LogsRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[common.Data], error) {
	f.logsRequest = req
	f.logsCtx = ctx

	return &fakeLogStream{ctx: ctx, lines: f.logLines, err: f.err}, nil
}

func (f *fakeMachineService) EtcdAlarmDisarm(_ context.Context, _ *emptypb.Empty, _ ...grpc.CallOption) (*machineapi.EtcdAlarmDisarmResponse, error) {
	return &machineapi.EtcdAlarmDisarmResponse{Messages: f.alarmDisarms}, f.err
}

func (f *fakeMachineService) EtcdForfeitLeadership(_ context.Context, _ *machineapi.EtcdForfeitLeadershipRequest, _ ...grpc.CallOption) (*machineapi.EtcdForfeitLeadershipResponse, error) {
	var msgs []*machineapi.EtcdForfeitLeadership
	if f.forfeit != nil {
		msgs = []*machineapi.EtcdForfeitLeadership{f.forfeit}
	}

	return &machineapi.EtcdForfeitLeadershipResponse{Messages: msgs}, f.err
}

// fakeLogStream sends its lines and then ends, or ends early when its context is cancelled. Like a
// gRPC stream, it reports a refusal by the server when a message is received, not when it opens.
type fakeLogStream struct {
	grpc.ClientStream

	ctx   context.Context //nolint:containedctx
	lines [][]byte
	err   error
}

// CloseSend ends the client's side of the stream, which client.ReadStream does right away.
func (s *fakeLogStream) CloseSend() error {
	return nil
}

func (s *fakeLogStream) Recv() (*common.Data, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}

	if s.err != nil {
		return nil, s.err
	}

	if len(s.lines) == 0 {
		return nil, io.EOF
	}

	line := s.lines[0]
	s.lines = s.lines[1:]

	return &common.Data{Bytes: line}, nil
}

// fakeImageService answers a pull with progress messages and then ends it, or fails it with err.
type fakeImageService struct {
	machineapi.ImageServiceClient

	progress int
	err      error

	requests []*machineapi.ImageServicePullRequest
}

func (f *fakeImageService) Pull(_ context.Context, req *machineapi.ImageServicePullRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[machineapi.ImageServicePullResponse], error) {
	f.requests = append(f.requests, req)

	return &fakePullStream{service: f}, nil
}

type fakePullStream struct {
	grpc.ClientStream

	service *fakeImageService
}

func (s *fakePullStream) Recv() (*machineapi.ImageServicePullResponse, error) {
	switch {
	case s.service.progress > 0:
		s.service.progress--

		return &machineapi.ImageServicePullResponse{}, nil
	case s.service.err != nil:
		return nil, s.service.err
	default:
		return nil, io.EOF
	}
}

func TestMachinedSocketActionsReturnTheActorOfTheFirstMessage(t *testing.T) {
	t.Parallel()

	fake := &fakeMachineService{
		reboots: []*machineapi.Reboot{{ActorId: "reboot-1"}, {ActorId: "reboot-2"}},
		resets:  []*machineapi.Reset{{ActorId: "reset-1"}},
	}
	m := &machinedSocket{machine: fake}

	actor, err := m.Reboot(t.Context(), &machineapi.RebootRequest{})
	require.NoError(t, err)
	assert.Equal(t, "reboot-1", actor)

	actor, err = m.Reset(t.Context(), &machineapi.ResetRequest{})
	require.NoError(t, err)
	assert.Equal(t, "reset-1", actor)
}

func TestMachinedSocketUpgradePullsTheInstallerIntoTheSystemContainerd(t *testing.T) {
	t.Parallel()

	images := &fakeImageService{progress: 2}
	m := &machinedSocket{
		machine: &fakeMachineService{upgrades: []*machineapi.Upgrade{{ActorId: "upgrade-1"}}},
		images:  images,
	}

	actor, err := m.Upgrade(t.Context(), &machineapi.UpgradeRequest{Image: "ghcr.io/heimdallos/installer:v1"})
	require.NoError(t, err)
	assert.Equal(t, "upgrade-1", actor)

	require.Len(t, images.requests, 1)
	assert.Equal(t, "ghcr.io/heimdallos/installer:v1", images.requests[0].GetImageRef())
	assert.Equal(t, common.ContainerDriver_CONTAINERD, images.requests[0].GetContainerd().GetDriver())
	assert.Equal(t, common.ContainerdNamespace_NS_SYSTEM, images.requests[0].GetContainerd().GetNamespace())
	assert.Zero(t, images.progress, "the pull must end before the upgrade starts")
}

func TestMachinedSocketUpgradeStopsWhenTheImageDoesNotExist(t *testing.T) {
	t.Parallel()

	machine := &fakeMachineService{upgrades: []*machineapi.Upgrade{{ActorId: "upgrade-1"}}}
	m := &machinedSocket{
		machine: machine,
		images:  &fakeImageService{err: status.Error(codes.NotFound, "no such tag")},
	}

	_, err := m.Upgrade(t.Context(), &machineapi.UpgradeRequest{Image: "ghcr.io/heimdallos/installer:missing"})
	require.ErrorContains(t, err, "ghcr.io/heimdallos/installer:missing")
	require.ErrorContains(t, err, "no such tag")
	assert.Zero(t, machine.upgradeCalls, "machined would retry the pull for minutes")
}

func TestMachinedSocketUpgradeLeavesOtherPullFailuresToMachined(t *testing.T) {
	t.Parallel()

	machine := &fakeMachineService{upgrades: []*machineapi.Upgrade{{ActorId: "upgrade-1"}}}
	m := &machinedSocket{
		machine: machine,
		images:  &fakeImageService{err: status.Error(codes.Unknown, "connection reset by peer")},
	}

	actor, err := m.Upgrade(t.Context(), &machineapi.UpgradeRequest{Image: "ghcr.io/heimdallos/installer:v1"})
	require.NoError(t, err)
	assert.Equal(t, "upgrade-1", actor)
	assert.Equal(t, 1, machine.upgradeCalls)
}

func TestMachinedSocketWrapsTheErrorsOfMachined(t *testing.T) {
	t.Parallel()

	refused := errors.New("refused by machined")
	m := &machinedSocket{machine: &fakeMachineService{err: refused}}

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
				machine: &fakeMachineService{err: refused},
				images:  &fakeImageService{},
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
			_, err := m.ServiceLog(t.Context(), "apid", false, -1)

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
	m := &machinedSocket{machine: &fakeMachineService{
		services: []*machineapi.ServiceList{{Services: services}},
	}}

	got, err := m.Services(t.Context())
	require.NoError(t, err)
	assert.Equal(t, services, got)

	empty := &machinedSocket{machine: &fakeMachineService{}}

	got, err = empty.Services(t.Context())
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestMachinedSocketEtcdMembersFailWithoutAMemberList(t *testing.T) {
	t.Parallel()

	m := &machinedSocket{machine: &fakeMachineService{}}

	_, err := m.EtcdMembers(t.Context())
	assert.ErrorContains(t, err, "no member list")
}

func TestMachinedSocketServiceLogReadsTheLogOfASystemService(t *testing.T) {
	t.Parallel()

	fake := &fakeMachineService{logLines: [][]byte{[]byte("first\n"), []byte("second\n")}}
	m := &machinedSocket{machine: fake}

	reader, err := m.ServiceLog(t.Context(), "apid", true, 10)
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

func TestMachinedSocketServiceLogOfAQuietServiceIsEmpty(t *testing.T) {
	t.Parallel()

	m := &machinedSocket{machine: &fakeMachineService{}}

	reader, err := m.ServiceLog(t.Context(), "apid", false, -1)
	require.NoError(t, err)

	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Empty(t, data)
	require.NoError(t, reader.Close())
}

// socketLogMachine is a node whose service logs are read through a machinedSocket.
type socketLogMachine struct {
	*fakeMachine

	socket *machinedSocket
}

func (m *socketLogMachine) ServiceLog(ctx context.Context, id string, follow bool, tailLines int) (io.ReadCloser, error) {
	return m.socket.ServiceLog(ctx, id, follow, tailLines)
}

func TestServiceLogReportsTheRefusalOfMachined(t *testing.T) {
	t.Parallel()

	s := NewServer(&socketLogMachine{
		fakeMachine: newNode(t, "worker-1", machine.TypeWorker),
		socket:      &machinedSocket{machine: &fakeMachineService{err: errors.New("log was not registered")}},
	}, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/nodeservices/worker-1.kubelet/log", "os:reader", ""))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "log was not registered")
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
