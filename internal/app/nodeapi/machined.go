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
	"strings"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/siderolabs/talos/internal/pkg/etcd"
	"github.com/siderolabs/talos/pkg/grpc/middleware/authz"
	commonapi "github.com/siderolabs/talos/pkg/machinery/api/common"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	etcdres "github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

// machinedSocket gives nodeapi the node through machined's local socket: the COSI state and the
// machine API, the same calls that apid forwards to machined.
type machinedSocket struct {
	machine machineapi.MachineServiceClient
	images  machineapi.ImageServiceClient
	state   state.State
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

// firstActorID returns the actor ID of the first message in a response, or "" when there is none.
func firstActorID[T interface{ GetActorId() string }](messages []T) string {
	if len(messages) == 0 {
		return ""
	}

	return messages[0].GetActorId()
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

// Shutdown powers off the node.
func (m *machinedSocket) Shutdown(ctx context.Context, req *machineapi.ShutdownRequest) (string, error) {
	resp, err := m.machine.Shutdown(attachRoles(ctx, role.MakeSet(role.Admin)), req)
	if err != nil {
		return "", fmt.Errorf("requesting shutdown: %w", err)
	}
	return firstActorID(resp.GetMessages()), nil
}

// ImageList lists images in containerd for the given namespace.
func (m *machinedSocket) ImageList(ctx context.Context, namespace commonapi.ContainerdNamespace) ([]*machineapi.ImageServiceListResponse, error) {
	stream, err := m.images.List(attachRoles(ctx, role.MakeSet(role.Reader)), &machineapi.ImageServiceListRequest{
		Containerd: &commonapi.ContainerdInstance{
			Namespace: namespace,
		},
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

// ListFiles lists files and directories at root.
func (m *machinedSocket) ListFiles(ctx context.Context, root string, recurse bool, depth int32) ([]*machineapi.FileInfo, error) {
	stream, err := m.machine.List(attachRoles(ctx, role.MakeSet(role.Admin)), &machineapi.ListRequest{
		Root:           root,
		Recurse:        recurse,
		RecursionDepth: depth,
	})
	if err != nil {
		return nil, fmt.Errorf("listing files: %w", err)
	}
	var result []*machineapi.FileInfo
	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return result, nil
		}
		if err != nil {
			return nil, fmt.Errorf("listing files: %w", err)
		}
		result = append(result, msg)
	}
}

// ReadFile streams the contents of a file.
func (m *machinedSocket) ReadFile(ctx context.Context, path string) (io.ReadCloser, error) {
	stream, err := m.machine.Read(attachRoles(ctx, role.MakeSet(role.Admin)), &machineapi.ReadRequest{
		Path: path,
	})
	if err != nil {
		return nil, fmt.Errorf("reading file: %w", err)
	}
	return client.ReadStream(stream)
}

// EtcdRemoveMember removes an etcd member by its numeric ID.
func (m *machinedSocket) EtcdRemoveMember(ctx context.Context, memberID uint64) error {
	_, err := m.machine.EtcdRemoveMemberByID(attachRoles(ctx, role.MakeSet(role.Admin)), &machineapi.EtcdRemoveMemberByIDRequest{
		MemberId: memberID,
	})
	if err != nil {
		return fmt.Errorf("removing etcd member: %w", err)
	}
	return nil
}

// EtcdDefragment defragments the etcd data directory on the local member.
func (m *machinedSocket) EtcdDefragment(ctx context.Context) error {
	_, err := m.machine.EtcdDefragment(attachRoles(ctx, role.MakeSet(role.Operator)), &emptypb.Empty{})
	if err != nil {
		return fmt.Errorf("defragmenting etcd: %w", err)
	}
	return nil
}

// EtcdDowngradeValidate validates an etcd cluster downgrade.
func (m *machinedSocket) EtcdDowngradeValidate(ctx context.Context, version string) (string, error) {
	resp, err := m.machine.EtcdDowngradeValidate(attachRoles(ctx, role.MakeSet(role.Admin)), &machineapi.EtcdDowngradeValidateRequest{Version: version})
	if err != nil {
		return "", fmt.Errorf("validating etcd downgrade: %w", err)
	}
	msgs := resp.GetMessages()
	if len(msgs) > 0 && msgs[0].GetClusterDowngrade() != nil {
		return msgs[0].GetClusterDowngrade().String(), nil
	}
	return "", nil
}

// EtcdDowngradeEnable enables an etcd cluster downgrade.
func (m *machinedSocket) EtcdDowngradeEnable(ctx context.Context, version string) (string, error) {
	resp, err := m.machine.EtcdDowngradeEnable(attachRoles(ctx, role.MakeSet(role.Admin)), &machineapi.EtcdDowngradeEnableRequest{Version: version})
	if err != nil {
		return "", fmt.Errorf("enabling etcd downgrade: %w", err)
	}
	msgs := resp.GetMessages()
	if len(msgs) > 0 && msgs[0].GetClusterDowngrade() != nil {
		return msgs[0].GetClusterDowngrade().String(), nil
	}
	return "", nil
}

// EtcdDowngradeCancel cancels an in-progress etcd cluster downgrade.
func (m *machinedSocket) EtcdDowngradeCancel(ctx context.Context) error {
	_, err := m.machine.EtcdDowngradeCancel(attachRoles(ctx, role.MakeSet(role.Admin)), &emptypb.Empty{})
	if err != nil {
		return fmt.Errorf("cancelling etcd downgrade: %w", err)
	}
	return nil
}
