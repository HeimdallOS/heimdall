// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/siderolabs/talos/internal/pkg/etcd"
	"github.com/siderolabs/talos/pkg/grpc/middleware/authz"
	commonapi "github.com/siderolabs/talos/pkg/machinery/api/common"
	diagnosticsapi "github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	storageapi "github.com/siderolabs/talos/pkg/machinery/api/storage"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	etcdres "github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

// machinedSocket gives nodeapi the node through machined's local socket: the COSI state and the
// machine API, the same calls that apid forwards to machined.
type machinedSocket struct {
	machine     machineapi.MachineServiceClient
	images      machineapi.ImageServiceClient
	diagnostics diagnosticsapi.DiagnosticsClient
	state       state.State
	storage     storageapi.StorageServiceClient
}

// Resources returns the COSI state of the node.
func (m *machinedSocket) Resources() state.State {
	return m.state
}

// Services returns the system services of the node and their state.
func (m *machinedSocket) Services(ctx context.Context) ([]*machineapi.ServiceInfo, error) {
	resp, err := m.machine.ServiceList(ctx, &emptypb.Empty{})
	if err != nil {
		return nil, fmt.Errorf("listing services: %w", err)
	}

	if len(resp.GetMessages()) == 0 {
		return nil, nil
	}

	return resp.GetMessages()[0].GetServices(), nil
}

// ServiceLog opens the log of a system service. A negative tailLines returns the whole log.
//
// gRPC reports that machined refused a stream only with its first message, so this waits for that
// message: a refusal is then an error here, and not a log which looks empty. A followed log
// without any lines yet therefore opens with its first line. Closing the reader ends the stream.
func (m *machinedSocket) ServiceLog(ctx context.Context, id string, follow bool, tailLines int) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancel(ctx)

	stream, err := m.machine.Logs(ctx, &machineapi.LogsRequest{
		Namespace: constants.SystemContainerdNamespace,
		Driver:    commonapi.ContainerDriver_CONTAINERD,
		Id:        id,
		Kind:      machineapi.LogKind_LOG_KIND_SERVICE,
		Follow:    follow,
		TailLines: logTailLines(tailLines),
	})
	if err != nil {
		cancel()

		return nil, fmt.Errorf("opening the log of service %s: %w", id, err)
	}

	first, err := stream.Recv()
	if errors.Is(err, io.EOF) {
		cancel()

		return io.NopCloser(strings.NewReader("")), nil
	}

	if err != nil {
		cancel()

		return nil, fmt.Errorf("opening the log of service %s: %w", id, err)
	}

	rest, err := client.ReadStream(stream)
	if err != nil {
		cancel()

		return nil, fmt.Errorf("reading the log of service %s: %w", id, err)
	}

	return &serviceLog{
		Reader: io.MultiReader(bytes.NewReader(first.GetBytes()), rest),
		rest:   rest,
		cancel: cancel,
	}, nil
}

// logTailLines converts a tail length to the machine API's field, where -1 means the whole log.
func logTailLines(tailLines int) int32 {
	switch {
	case tailLines < 0:
		return -1
	case tailLines > math.MaxInt32:
		return math.MaxInt32
	default:
		return int32(tailLines)
	}
}

// EtcdMembers lists the etcd members; it fails on a node which is not a control plane.
func (m *machinedSocket) EtcdMembers(ctx context.Context) ([]*machineapi.EtcdMember, error) {
	resp, err := m.machine.EtcdMemberList(ctx, &machineapi.EtcdMemberListRequest{})
	if err != nil {
		return nil, fmt.Errorf("listing etcd members: %w", err)
	}

	if len(resp.GetMessages()) == 0 {
		return nil, errors.New("etcd returned no member list")
	}

	return resp.GetMessages()[0].GetMembers(), nil
}

// EtcdMemberStatus asks the etcd member at the client URL for its status and returns an error
// when it does not answer or reports errors.
//
// The machine API reports the status of the local member only, so this asks etcd directly, with
// the client credentials machined keeps in its state. The same credentials on disk belong to the
// etcd user, and nodeapi has no capability that lets root read them.
func (m *machinedSocket) EtcdMemberStatus(ctx context.Context, clientURL string) error {
	clientSpec, err := safe.StateGetByID[*etcdres.ClientSpec](ctx, m.state, etcdres.ClientSpecID)
	if err != nil {
		return fmt.Errorf("reading the etcd client credentials: %w", err)
	}

	etcdClient, err := etcd.NewClientFromSpec(ctx, clientSpec.TypedSpec(), []string{clientURL})
	if err != nil {
		return fmt.Errorf("creating a client for the etcd member at %s: %w", clientURL, err)
	}

	defer etcdClient.Close() //nolint:errcheck

	resp, err := etcdClient.Status(ctx, clientURL)
	if err != nil {
		return fmt.Errorf("reading etcd member status at %s: %w", clientURL, err)
	}

	if len(resp.Errors) > 0 {
		return errors.New(strings.Join(resp.Errors, "; "))
	}

	return nil
}

// EtcdRemoveMember removes the member with the ID from the etcd cluster.
func (m *machinedSocket) EtcdRemoveMember(ctx context.Context, id uint64) error {
	if _, err := m.machine.EtcdRemoveMemberByID(ctx, &machineapi.EtcdRemoveMemberByIDRequest{MemberId: id}); err != nil {
		return fmt.Errorf("removing an etcd member: %w", err)
	}

	return nil
}

// EtcdDefragment defragments the etcd database of the node and returns when etcd is done.
func (m *machinedSocket) EtcdDefragment(ctx context.Context) error {
	if _, err := m.machine.EtcdDefragment(ctx, &emptypb.Empty{}); err != nil {
		return fmt.Errorf("defragmenting etcd: %w", err)
	}

	return nil
}

// EtcdDowngrade validates, enables or cancels a downgrade of the etcd cluster and returns the version
// of the cluster.
func (m *machinedSocket) EtcdDowngrade(ctx context.Context, action, version string) (string, error) {
	switch action {
	case downgradeValidate:
		resp, err := m.machine.EtcdDowngradeValidate(ctx, &machineapi.EtcdDowngradeValidateRequest{Version: version})

		return etcdClusterVersion(resp.GetMessages(), err)
	case downgradeEnable:
		resp, err := m.machine.EtcdDowngradeEnable(ctx, &machineapi.EtcdDowngradeEnableRequest{Version: version})

		return etcdClusterVersion(resp.GetMessages(), err)
	case downgradeCancel:
		resp, err := m.machine.EtcdDowngradeCancel(ctx, &emptypb.Empty{})

		return etcdClusterVersion(resp.GetMessages(), err)
	default:
		return "", fmt.Errorf("unknown etcd downgrade action %q", action)
	}
}

// etcdClusterVersion returns the cluster version in the first message of an answer about a downgrade.
func etcdClusterVersion[T interface {
	GetClusterDowngrade() *machineapi.EtcdClusterDowngrade
}](messages []T, err error) (string, error) {
	if err != nil {
		return "", fmt.Errorf("downgrading etcd: %w", err)
	}

	if len(messages) == 0 {
		return "", nil
	}

	return messages[0].GetClusterDowngrade().GetClusterVersion(), nil
}

// Reboot starts a reboot and returns the actor ID of the request.
func (m *machinedSocket) Reboot(ctx context.Context, req *machineapi.RebootRequest) (string, error) {
	resp, err := m.machine.Reboot(ctx, req)
	if err != nil {
		return "", fmt.Errorf("rebooting: %w", err)
	}

	return firstActorID(resp.GetMessages()), nil
}

// Reset starts a reset and returns the actor ID of the request.
func (m *machinedSocket) Reset(ctx context.Context, req *machineapi.ResetRequest) (string, error) {
	resp, err := m.machine.Reset(ctx, req)
	if err != nil {
		return "", fmt.Errorf("resetting: %w", err)
	}

	return firstActorID(resp.GetMessages()), nil
}

// UploadEtcdSnapshot sends an etcd snapshot to machined and returns its size.
//
// machined puts the snapshot in place only when the stream ends without an error. An upload that
// breaks off therefore has to cancel the stream: ending it would pass the part off as the whole.
func (m *machinedSocket) UploadEtcdSnapshot(ctx context.Context, snapshot io.Reader) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	stream, err := m.machine.EtcdRecover(ctx)
	if err != nil {
		return 0, fmt.Errorf("opening the upload of the etcd snapshot: %w", err)
	}

	size, err := io.Copy(snapshotStream{stream}, snapshot)
	if err != nil {
		return 0, fmt.Errorf("uploading the etcd snapshot: %w", err)
	}

	if _, err := stream.CloseAndRecv(); err != nil {
		return 0, fmt.Errorf("finishing the upload of the etcd snapshot: %w", err)
	}

	return size, nil
}

// RecoverEtcd starts etcd on this node from the uploaded snapshot. machined answers as soon as it
// has accepted the request; the result appears in the etcd membership status of the node.
func (m *machinedSocket) RecoverEtcd(ctx context.Context, skipHashCheck bool) error {
	if _, err := m.machine.Bootstrap(ctx, &machineapi.BootstrapRequest{
		RecoverEtcd:          true,
		RecoverSkipHashCheck: skipHashCheck,
	}); err != nil {
		return fmt.Errorf("starting etcd from the snapshot: %w", err)
	}

	return nil
}

// firstActorID returns the actor ID of the first message in a response, or "" when there is none.
func firstActorID[T interface{ GetActorId() string }](messages []T) string {
	if len(messages) == 0 {
		return ""
	}

	return messages[0].GetActorId()
}

// uploadChunkSize is how much of a snapshot one message to machined carries.
const uploadChunkSize = 32 * 1024

// snapshotStream writes a snapshot to an upload stream of machined.
type snapshotStream struct {
	stream grpc.ClientStreamingClient[commonapi.Data, machineapi.EtcdRecoverResponse]
}

// Write sends p in messages of uploadChunkSize. machined refuses messages over 4 MiB, and io.Copy
// passes on as much at once as its source gives it.
func (s snapshotStream) Write(p []byte) (int, error) {
	sent := 0

	for chunk := range slices.Chunk(p, uploadChunkSize) {
		if err := s.send(chunk); err != nil {
			return sent, err
		}

		sent += len(chunk)
	}

	return sent, nil
}

// send sends one message, and reports why machined ended the stream if it did.
func (s snapshotStream) send(chunk []byte) error {
	err := s.stream.Send(&commonapi.Data{Bytes: chunk})
	if err == nil {
		return nil
	}

	// io.EOF only says that machined ended the stream; the reason comes with its response
	if errors.Is(err, io.EOF) {
		if _, err = s.stream.CloseAndRecv(); err == nil {
			return errors.New("machined ended the upload early")
		}
	}

	return fmt.Errorf("sending to machined: %w", err)
}

// serviceLog reads a log stream of machined and ends the stream when it is closed.
type serviceLog struct {
	io.Reader

	rest   io.Closer
	cancel context.CancelFunc
}

// Close closes the reader and ends its stream.
func (l *serviceLog) Close() error {
	l.cancel()

	if err := l.rest.Close(); err != nil {
		return fmt.Errorf("closing the log stream: %w", err)
	}

	return nil
}

// withRoles returns dial options that send the given node API roles with every call, so that
// machined authorizes nodeapi's calls by them instead of by its fallback for the local socket.
func withRoles(roles role.Set) []grpc.DialOption {
	return []grpc.DialOption{
		grpc.WithChainUnaryInterceptor(unaryWithRoles(roles)),
		grpc.WithChainStreamInterceptor(streamWithRoles(roles)),
	}
}

// unaryWithRoles adds the roles to the outgoing metadata of a unary call.
func unaryWithRoles(roles role.Set) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		return invoker(attachRoles(ctx, roles), method, req, reply, cc, opts...)
	}
}

// streamWithRoles adds the roles to the outgoing metadata of a streaming call.
func streamWithRoles(roles role.Set) grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		return streamer(attachRoles(ctx, roles), desc, cc, method, opts...)
	}
}

// attachRoles returns a context whose outgoing metadata carries the roles, keeping any metadata
// the context already had.
func attachRoles(ctx context.Context, roles role.Set) context.Context {
	md, _ := metadata.FromOutgoingContext(ctx)
	md = md.Copy()

	authz.SetMetadata(md, roles)

	return metadata.NewOutgoingContext(ctx, md)
}

// ImageList lists images in containerd for the given namespace.
func (m *machinedSocket) ImageList(ctx context.Context, inst *commonapi.ContainerdInstance) ([]*machineapi.ImageServiceListResponse, error) {
	stream, err := m.images.List(attachRoles(ctx, role.MakeSet(role.Reader)), &machineapi.ImageServiceListRequest{
		Containerd: inst,
	})
	if err != nil {
		return nil, fmt.Errorf("listing images: %w", err)
	}

	var result []*machineapi.ImageServiceListResponse

	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return result, nil
		}

		if err != nil {
			return nil, fmt.Errorf("listing images: %w", err)
		}

		result = append(result, msg)
	}
}

// EtcdAlarmDisarm disarms all etcd alarms on the node.
func (m *machinedSocket) EtcdAlarmDisarm(ctx context.Context) ([]*machineapi.EtcdMemberAlarm, error) {
	resp, err := m.machine.EtcdAlarmDisarm(ctx, &emptypb.Empty{})
	if err != nil {
		return nil, fmt.Errorf("disarming etcd alarms: %w", err)
	}

	if len(resp.GetMessages()) == 0 {
		return nil, nil
	}

	return resp.GetMessages()[0].GetMemberAlarms(), nil
}

// EtcdForfeitLeadership asks the local etcd member to give up leadership.
func (m *machinedSocket) EtcdForfeitLeadership(ctx context.Context) (string, error) {
	resp, err := m.machine.EtcdForfeitLeadership(ctx, &machineapi.EtcdForfeitLeadershipRequest{})
	if err != nil {
		return "", fmt.Errorf("forfeiting etcd leadership: %w", err)
	}

	if len(resp.GetMessages()) == 0 {
		return "", nil
	}

	return resp.GetMessages()[0].GetMember(), nil
}

// Diagnostics returns the diagnostics gRPC client for network checks.
func (m *machinedSocket) Diagnostics() diagnosticsapi.DiagnosticsClient {
	return m.diagnostics
}

// EtcdSnapshot streams a raw etcd snapshot to w.
func (m *machinedSocket) EtcdSnapshot(ctx context.Context, w io.Writer) error {
	stream, err := m.machine.EtcdSnapshot(attachRoles(ctx, role.MakeSet(role.Operator)), &machineapi.EtcdSnapshotRequest{})
	if err != nil {
		return fmt.Errorf("requesting etcd snapshot: %w", err)
	}
	// EtcdSnapshot returns grpc.ServerStreamingClient[commonapi.Data] — drain chunks into w.
	for {
		chunk, err := stream.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}

			return fmt.Errorf("streaming etcd snapshot: %w", err)
		}

		if _, werr := w.Write(chunk.GetBytes()); werr != nil {
			return fmt.Errorf("writing snapshot chunk: %w", werr)
		}
	}
}

// Dmesg opens a stream of kernel messages.
func (m *machinedSocket) Dmesg(ctx context.Context, follow, tail bool) (io.ReadCloser, error) {
	stream, err := m.machine.Dmesg(attachRoles(ctx, role.MakeSet(role.Reader)), &machineapi.DmesgRequest{
		Follow: follow,
		Tail:   tail,
	})
	if err != nil {
		return nil, fmt.Errorf("opening dmesg: %w", err)
	}

	return client.ReadStream(stream)
}

// PacketCapture starts a pcap capture and returns the binary stream.
func (m *machinedSocket) PacketCapture(ctx context.Context, iface string, promiscuous bool, snapLen uint32) (io.ReadCloser, error) {
	stream, err := m.machine.PacketCapture(attachRoles(ctx, role.MakeSet(role.Operator)), &machineapi.PacketCaptureRequest{
		Interface:   iface,
		Promiscuous: promiscuous,
		SnapLen:     snapLen,
	})
	if err != nil {
		return nil, fmt.Errorf("starting packet capture: %w", err)
	}

	return client.ReadStream(stream)
}

// ApplyConfiguration applies a machine configuration to the node.
func (m *machinedSocket) ApplyConfiguration(ctx context.Context, req *machineapi.ApplyConfigurationRequest) (*machineapi.ApplyConfiguration, error) {
	resp, err := m.machine.ApplyConfiguration(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("applying configuration: %w", err)
	}

	if len(resp.GetMessages()) == 0 {
		return &machineapi.ApplyConfiguration{}, nil
	}

	return resp.GetMessages()[0], nil
}

// WipeBlockDevices wipes the named block devices on the node and returns when they are wiped.
func (m *machinedSocket) WipeBlockDevices(ctx context.Context, req *storageapi.BlockDeviceWipeRequest) error {
	if _, err := m.storage.BlockDeviceWipe(ctx, req); err != nil {
		return fmt.Errorf("wiping block devices: %w", err)
	}

	return nil
}
