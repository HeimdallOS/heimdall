// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package director_test

import (
	"context"
	"crypto/tls"
	"net"
	"path/filepath"
	"testing"

	"github.com/siderolabs/grpc-proxy/proxy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	apidbackend "github.com/siderolabs/talos/internal/app/apid/pkg/backend"
	"github.com/siderolabs/talos/internal/app/apid/pkg/director"
	"github.com/siderolabs/talos/pkg/grpc/middleware/authz"
	"github.com/siderolabs/talos/pkg/grpc/proxy/backend"
	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
)

// TestForward reboots a node through the apid of another one. The node has to learn that it may stop
// even if etcd loses its quorum, or it refuses although the user has insisted.
func TestForward(t *testing.T) {
	t.Parallel()

	target := &fakeMachined{allowed: make(chan bool, 1)}

	machined := grpc.NewServer()
	machine.RegisterMachineServiceServer(machined, target)

	targetAPID := newAPID(t, nil, serve(t, "machined.sock", machined))
	next := newNextNode(t, serve(t, "target.sock", targetAPID))

	endpointAPID := newAPID(t, func(string) (proxy.Backend, error) { return next, nil }, "unused.sock")
	node := machine.NewMachineServiceClient(dial(t, serve(t, "endpoint.sock", endpointAPID)))

	ctx := client.WithNode(t.Context(), "cp-2")

	_, err := node.Reboot(client.WithQuorumLossAllowed(ctx), &machine.RebootRequest{})
	require.NoError(t, err)
	assert.True(t, <-target.allowed, "the request allows it")

	_, err = node.Reboot(ctx, &machine.RebootRequest{})
	require.NoError(t, err)
	assert.False(t, <-target.allowed, "the request says nothing about it")
}

// fakeMachined tells the test what each reboot request says about the quorum of etcd.
type fakeMachined struct {
	machine.UnimplementedMachineServiceServer

	allowed chan bool
}

func (m *fakeMachined) Reboot(ctx context.Context, _ *machine.RebootRequest) (*machine.RebootResponse, error) {
	m.allowed <- client.QuorumLossAllowed(ctx)

	return &machine.RebootResponse{Messages: []*machine.Reboot{{}}}, nil
}

// nextNode is the backend that apid uses for another node, with a local socket in place of the network.
type nextNode struct {
	*apidbackend.APID

	conn *grpc.ClientConn
}

func newNextNode(t *testing.T, socket string) *nextNode {
	remote, err := apidbackend.NewAPID("127.0.0.1", func() (*tls.Config, error) { return &tls.Config{}, nil })
	require.NoError(t, err)

	t.Cleanup(remote.Close)

	return &nextNode{APID: remote, conn: dial(t, socket, grpc.WithDefaultCallOptions(grpc.ForceCodecV2(proxy.Codec())))}
}

// GetConnection implements proxy.Backend.
func (n *nextNode) GetConnection(ctx context.Context, method string) (context.Context, *grpc.ClientConn, error) {
	outCtx, _, err := n.APID.GetConnection(ctx, method)

	return outCtx, n.conn, err
}

func newAPID(t *testing.T, remote director.RemoteBackendFactory, machinedSocket string) *grpc.Server {
	local := backend.NewLocal("machined", machinedSocket)

	t.Cleanup(func() { local.Close() }) //nolint:errcheck

	router := director.NewRouter(remote, local, &mockLocalAddressProvider{}, false, t.Logf)

	return grpc.NewServer(
		grpc.ForceServerCodecV2(proxy.Codec()),
		grpc.UnknownServiceHandler(proxy.TransparentHandler(router.Director, proxy.WithStreamedDetector(router.StreamedDetector))),
		grpc.StreamInterceptor((&authz.Injector{Mode: authz.Disabled}).StreamInterceptor()),
	)
}

// serve runs a server on a socket until the test ends, and returns the path of the socket.
func serve(t *testing.T, name string, server *grpc.Server) string {
	socket := filepath.Join(t.TempDir(), name)

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	require.NoError(t, err)

	go server.Serve(listener) //nolint:errcheck

	t.Cleanup(server.Stop)

	return socket
}

func dial(t *testing.T, socket string, opts ...grpc.DialOption) *grpc.ClientConn {
	conn, err := grpc.NewClient("unix:"+socket, append(opts, grpc.WithTransportCredentials(insecure.NewCredentials()))...)
	require.NoError(t, err)

	t.Cleanup(func() { conn.Close() }) //nolint:errcheck

	return conn
}
