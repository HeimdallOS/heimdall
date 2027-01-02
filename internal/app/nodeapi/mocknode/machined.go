// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cosi-project/runtime/api/v1alpha1"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/protobuf/server"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/siderolabs/talos/internal/app/internal/machinehelper"
	"github.com/siderolabs/talos/pkg/machinery/api/common"
	diagnosticsapi "github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
)

// linkName is the network interface of every node.
const linkName = "eth0"

// etcdMembers are the members that the mock of machined reports. Only the first is a node here; with
// the others the cluster keeps its quorum, so a reset or a removal is possible.
var etcdMembers = []struct {
	name string
	id   uint64
}{{controlPlaneName, 1}, {"cp-2", 2}, {"cp-3", 3}}

// machined is a mock of machined on one node. What it doesn't implement, it refuses as unimplemented.
type machined struct {
	machineapi.UnimplementedMachineServiceServer

	node    string
	state   state.State
	verbose bool

	mu      sync.Mutex
	members []*machineapi.EtcdMember
}

func newMachined(node string, st state.State, c *cluster, verbose bool) *machined {
	m := &machined{node: node, state: st, verbose: verbose}

	if node == controlPlaneName {
		for _, member := range etcdMembers {
			m.members = append(m.members, &machineapi.EtcdMember{
				Id: member.id, Hostname: member.name, ClientUrls: []string{c.etcd}, PeerUrls: []string{"https://" + member.name + ":2380"},
			})
		}
	}

	return m
}

// start serves the API of machined on the socket until ctx ends.
func (m *machined) start(ctx context.Context, group *errgroup.Group, socket string) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("listening for the mock of machined: %w", err)
	}

	srv := grpc.NewServer(
		grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
			m.logCall(info.FullMethod, req)

			if method := methodName(info.FullMethod); strings.HasPrefix(method, "Etcd") {
				if err := machinehelper.CheckControlplane(ctx, m.state, method); err != nil {
					return nil, err //nolint:wrapcheck // it is the answer of machined
				}
			}

			return handler(ctx, req)
		}),
		grpc.StreamInterceptor(func(impl any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
			return handler(impl, &loggedStream{ServerStream: stream, log: func(req any) { m.logCall(info.FullMethod, req) }})
		}),
	)

	machineapi.RegisterMachineServiceServer(srv, m)
	machineapi.RegisterImageServiceServer(srv, &images{})
	diagnosticsapi.RegisterDiagnosticsServer(srv, &diagnostics{})
	v1alpha1.RegisterStateServer(srv, server.NewState(m.state))

	group.Go(func() error {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			return fmt.Errorf("serving the mock of machined: %w", err)
		}

		return nil
	})

	context.AfterFunc(ctx, srv.Stop)

	return nil
}

// loggedStream logs the request of a call that is answered with a stream.
type loggedStream struct {
	grpc.ServerStream

	log func(req any)
}

// RecvMsg implements grpc.ServerStream.
func (s *loggedStream) RecvMsg(msg any) error {
	err := s.ServerStream.RecvMsg(msg)
	if err == nil {
		s.log(msg)
	}

	return err //nolint:wrapcheck // gRPC compares it
}

// reads are the calls that answer nearly every request, so they are logged only on demand.
var reads = []string{"Get", "List", "Watch", "ServiceList", "EtcdMemberList"}

// logCall shows what nodeapi asked for.
func (m *machined) logCall(method string, req any) {
	method = methodName(method)

	if m.verbose || !slices.Contains(reads, method) {
		log.Printf("machined on %s: %s {%.200s}", m.node, method, fmt.Sprint(req))
	}
}

// methodName returns the last part of a name such as /machine.MachineService/Reboot.
func methodName(full string) string {
	return full[strings.LastIndex(full, "/")+1:]
}

// ServiceList implements the machine API.
func (m *machined) ServiceList(context.Context, *emptypb.Empty) (*machineapi.ServiceListResponse, error) {
	list := &machineapi.ServiceList{}

	for _, id := range m.serviceIDs() {
		list.Services = append(list.Services, &machineapi.ServiceInfo{
			Id:     id,
			State:  "Running",
			Health: &machineapi.ServiceHealth{Healthy: true, LastChange: timestamppb.Now()},
			Events: &machineapi.ServiceEvents{},
		})
	}

	return &machineapi.ServiceListResponse{Messages: []*machineapi.ServiceList{list}}, nil
}

func (m *machined) serviceIDs() []string {
	ids := []string{"apid", "kubelet", "machined", "nodeapi"}

	if m.node == controlPlaneName {
		ids = append(ids, "etcd")
	}

	return ids
}

// Logs implements the machine API.
func (m *machined) Logs(req *machineapi.LogsRequest, stream grpc.ServerStreamingServer[common.Data]) error {
	if !slices.Contains(m.serviceIDs(), req.GetId()) {
		return status.Errorf(codes.NotFound, "log %q was not registered", req.GetId())
	}

	return sendLines(stream, "log of "+req.GetId(), req.GetFollow())
}

// Dmesg implements the machine API.
func (m *machined) Dmesg(req *machineapi.DmesgRequest, stream grpc.ServerStreamingServer[common.Data]) error {
	return sendLines(stream, "kernel message", req.GetFollow())
}

// sendLines sends three lines, and when the client follows, another one every second.
func sendLines(stream grpc.ServerStreamingServer[common.Data], text string, follow bool) error {
	for i := 1; ; i++ {
		if err := stream.Send(&common.Data{Bytes: fmt.Appendf(nil, "%s %d\n", text, i)}); err != nil {
			return err //nolint:wrapcheck // the client is gone
		}

		if i < 3 {
			continue
		}

		if !follow {
			return nil
		}

		if err := pause(stream.Context(), time.Second); err != nil {
			return err
		}
	}
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// PacketCapture implements the machine API: it sends a capture with one packet per second.
func (m *machined) PacketCapture(req *machineapi.PacketCaptureRequest, stream grpc.ServerStreamingServer[common.Data]) error {
	if _, err := safe.StateGetByID[*network.LinkStatus](stream.Context(), m.state, req.GetInterface()); err != nil {
		return status.Errorf(codes.NotFound, "interface %q not found", req.GetInterface())
	}

	// the header of the pcap format: magic number, version 2.4, time zone, accuracy, size limit, Ethernet
	header := binary.LittleEndian.AppendUint32(nil, 0xa1b2c3d4)
	header = binary.LittleEndian.AppendUint16(header, 2)
	header = binary.LittleEndian.AppendUint16(header, 4)
	header = binary.LittleEndian.AppendUint64(header, 0)
	header = binary.LittleEndian.AppendUint32(header, max(req.GetSnapLen(), 64))
	header = binary.LittleEndian.AppendUint32(header, 1)

	if err := stream.Send(&common.Data{Bytes: header}); err != nil {
		return err //nolint:wrapcheck // the client is gone
	}

	// an Ethernet broadcast of an experimental type, as long as the shortest frame
	frame := make([]byte, 60)
	copy(frame, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x02, 0, 0, 0, 0, 1, 0x88, 0xb5})

	for {
		now := time.Now()

		packet := binary.LittleEndian.AppendUint32(nil, uint32(now.Unix()))
		packet = binary.LittleEndian.AppendUint32(packet, uint32(now.Nanosecond()/1000))
		packet = binary.LittleEndian.AppendUint32(packet, uint32(len(frame)))
		packet = binary.LittleEndian.AppendUint32(packet, uint32(len(frame)))

		if err := stream.Send(&common.Data{Bytes: append(packet, frame...)}); err != nil {
			return err //nolint:wrapcheck // the client is gone
		}

		if err := pause(stream.Context(), time.Second); err != nil {
			return err
		}
	}
}

// Reboot implements the machine API.
func (m *machined) Reboot(context.Context, *machineapi.RebootRequest) (*machineapi.RebootResponse, error) {
	return &machineapi.RebootResponse{Messages: []*machineapi.Reboot{{ActorId: "mock-reboot"}}}, nil
}

// Reset implements the machine API.
func (m *machined) Reset(context.Context, *machineapi.ResetRequest) (*machineapi.ResetResponse, error) {
	return &machineapi.ResetResponse{Messages: []*machineapi.Reset{{ActorId: "mock-reset"}}}, nil
}

// Upgrade implements the machine API.
func (m *machined) Upgrade(context.Context, *machineapi.UpgradeRequest) (*machineapi.UpgradeResponse, error) {
	return &machineapi.UpgradeResponse{Messages: []*machineapi.Upgrade{{Ack: "mock", ActorId: "mock-upgrade"}}}, nil
}

// images is a mock of the image service.
type images struct {
	machineapi.UnimplementedImageServiceServer
}

// List implements the image service.
func (*images) List(_ *machineapi.ImageServiceListRequest, stream grpc.ServerStreamingServer[machineapi.ImageServiceListResponse]) error {
	for i, name := range []string{"registry.k8s.io/pause:3.10", "registry.k8s.io/etcd:3.7.3-0"} {
		if err := stream.Send(&machineapi.ImageServiceListResponse{
			Name: name, Digest: fmt.Sprintf("sha256:%064d", i+1), Size: int64(i+1) * 1 << 20, CreatedAt: timestamppb.Now(),
		}); err != nil {
			return err //nolint:wrapcheck // the client is gone
		}
	}

	return nil
}

// Pull implements the image service. An image with "missing" in its name doesn't exist.
func (*images) Pull(req *machineapi.ImageServicePullRequest, stream grpc.ServerStreamingServer[machineapi.ImageServicePullResponse]) error {
	if err := pause(stream.Context(), time.Second); err != nil {
		return err
	}

	if strings.Contains(req.GetImageRef(), "missing") {
		return status.Errorf(codes.NotFound, "%s: not found", req.GetImageRef())
	}

	return stream.Send(&machineapi.ImageServicePullResponse{ //nolint:wrapcheck // the client is gone
		Response: &machineapi.ImageServicePullResponse_Name{Name: req.GetImageRef()},
	})
}
