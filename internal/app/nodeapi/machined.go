// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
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
	"github.com/siderolabs/talos/pkg/machinery/api/common"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	etcdres "github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

// machinedSocket gives nodeapi the node through machined's local socket: the COSI state and the
// machine API, the same calls that apid forwards to machined.
type machinedSocket struct {
	// ctx bounds the streams that outlive a single call, such as a followed service log.
	ctx     context.Context //nolint:containedctx
	machine machineapi.MachineServiceClient
	state   state.State
	// pull pulls an installer image before an upgrade; nil means pullInstaller.
	pull func(ctx context.Context, ref string) error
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
// Closing the reader ends the stream from machined.
func (m *machinedSocket) ServiceLog(id string, follow bool, tailLines int) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancel(m.ctx)

	stream, err := m.machine.Logs(ctx, &machineapi.LogsRequest{
		Namespace: constants.SystemContainerdNamespace,
		Driver:    common.ContainerDriver_CONTAINERD,
		Id:        id,
		Kind:      machineapi.LogKind_LOG_KIND_SERVICE,
		Follow:    follow,
		TailLines: logTailLines(tailLines),
	})
	if err != nil {
		cancel()

		return nil, fmt.Errorf("opening the log of service %s: %w", id, err)
	}

	reader, err := client.ReadStream(stream)
	if err != nil {
		cancel()

		return nil, fmt.Errorf("reading the log of service %s: %w", id, err)
	}

	return &cancelOnClose{ReadCloser: reader, cancel: cancel}, nil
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

// cancelOnClose ends the stream behind a reader when the reader is closed.
type cancelOnClose struct {
	io.ReadCloser

	cancel context.CancelFunc
}

// Close closes the reader and ends its stream.
func (c *cancelOnClose) Close() error {
	c.cancel()

	if err := c.ReadCloser.Close(); err != nil {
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
