// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package launcher serves the heimdall.diagnostics.Diagnostics API in machined.
//
// The checks parse what other hosts answer, so they do not run in PID 1: every request gets a
// process of its own, started from the init binary as /usr/bin/diagnostics. It runs as a non-root
// user with CAP_NET_RAW only, under a memory limit, and ends with the request. A crash fails that
// request and nothing else.
package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"syscall"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	diagnosticsapp "github.com/siderolabs/talos/internal/app/diagnostics"
	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/events"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/process"
	"github.com/siderolabs/talos/internal/pkg/capability"
	"github.com/siderolabs/talos/internal/pkg/cgroup"
	"github.com/siderolabs/talos/internal/pkg/selinux/selabel"
	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

const (
	// logID is the ID of the log of all diagnostics processes, for talosctl logs.
	logID = "diagnostics"

	// capNetRaw lets ping and traceroute open raw ICMP sockets.
	capNetRaw = "cap_net_raw"

	// exitTimeout bounds the wait for the exit status of a process that closed its connection.
	exitTimeout = 5 * time.Second
)

// Server implements diagnostics.DiagnosticsServer by passing each request to a new process.
type Server struct {
	diagnostics.UnimplementedDiagnosticsServer

	logging     runtime.LoggingManager
	logger      *zap.Logger
	nameservers diagnosticsapp.NameserversFunc
	path        string
	cgroup      string
}

// New creates the server. nameservers returns the DNS servers configured on the node.
func New(logging runtime.LoggingManager, logger *zap.Logger, nameservers diagnosticsapp.NameserversFunc) *Server {
	return &Server{
		logging:     logging,
		logger:      logger,
		nameservers: nameservers,
		path:        "/usr/bin/diagnostics",
		cgroup:      constants.CgroupDiagnostics,
	}
}

// Ping implements diagnostics.DiagnosticsServer.
func (s *Server) Ping(req *diagnostics.PingRequest, srv diagnostics.Diagnostics_PingServer) error {
	return forward(s, nil, srv, func(ctx context.Context, c diagnostics.DiagnosticsClient) (grpc.ServerStreamingClient[diagnostics.PingResponse], error) {
		return c.Ping(ctx, req)
	})
}

// Traceroute implements diagnostics.DiagnosticsServer.
func (s *Server) Traceroute(req *diagnostics.TracerouteRequest, srv diagnostics.Diagnostics_TracerouteServer) error {
	return forward(s, nil, srv, func(ctx context.Context, c diagnostics.DiagnosticsClient) (grpc.ServerStreamingClient[diagnostics.TracerouteResponse], error) {
		return c.Traceroute(ctx, req)
	})
}

// Resolve implements diagnostics.DiagnosticsServer.
func (s *Server) Resolve(req *diagnostics.ResolveRequest, srv diagnostics.Diagnostics_ResolveServer) error {
	var nameservers []diagnosticsapp.Nameserver

	if req.GetServer() == "" {
		var err error

		if nameservers, err = s.nameservers(srv.Context()); err != nil {
			return status.Errorf(codes.Internal, "reading the resolvers of the node: %v", err)
		}
	}

	return forward(s, nameservers, srv, func(ctx context.Context, c diagnostics.DiagnosticsClient) (grpc.ServerStreamingClient[diagnostics.ResolveResponse], error) {
		return c.Resolve(ctx, req)
	})
}

// HTTPCheck implements diagnostics.DiagnosticsServer.
func (s *Server) HTTPCheck(req *diagnostics.HTTPCheckRequest, srv diagnostics.Diagnostics_HTTPCheckServer) error {
	return forward(s, nil, srv, func(ctx context.Context, c diagnostics.DiagnosticsClient) (grpc.ServerStreamingClient[diagnostics.HTTPCheckResponse], error) {
		return c.HTTPCheck(ctx, req)
	})
}

// forward starts a process, sends it the request with call, and copies its answers to srv. The
// process has ended when forward returns.
func forward[Resp any](
	s *Server,
	nameservers []diagnosticsapp.Nameserver,
	srv grpc.ServerStreamingServer[Resp],
	call func(context.Context, diagnostics.DiagnosticsClient) (grpc.ServerStreamingClient[Resp], error),
) error {
	p, err := s.start(srv.Context(), nameservers)
	if err != nil {
		return status.Errorf(codes.Internal, "starting a diagnostics process: %v", err)
	}

	defer p.stop()

	stream, err := call(srv.Context(), diagnostics.NewDiagnosticsClient(p.client))
	if err != nil {
		return p.explain(err)
	}

	for {
		resp, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return p.explain(err)
		}

		if err := srv.Send(resp); err != nil {
			return fmt.Errorf("sending the result to the client: %w", err)
		}
	}
}

// checkProcess is a running diagnostics process and the connection to it.
type checkProcess struct {
	conn   net.Conn
	client *grpc.ClientConn
	cancel context.CancelFunc
	// done is closed when the process has ended; err then says how, and is nil after a clean exit.
	done chan struct{}
	err  error
}

// start starts a process that serves the API on one end of a socket pair, and connects to it.
func (s *Server) start(ctx context.Context, nameservers []diagnosticsapp.Nameserver) (*checkProcess, error) {
	arg, err := json.Marshal(nameservers)
	if err != nil {
		return nil, fmt.Errorf("encoding the DNS servers of the node: %w", err)
	}

	// the parent cgroup holds the limits, which all processes share
	if _, err = cgroup.CreateCgroup(s.cgroup); err != nil {
		return nil, err
	}

	conn, socket, err := socketPair()
	if err != nil {
		return nil, err
	}

	client, err := grpc.NewClient(
		"passthrough:///"+logID,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(dialOnce(conn)),
	)
	if err != nil {
		conn.Close()   //nolint:errcheck
		socket.Close() //nolint:errcheck

		return nil, fmt.Errorf("creating a client for the process: %w", err)
	}

	ctx, cancel := context.WithCancel(ctx)
	p := &checkProcess{conn: conn, client: client, cancel: cancel, done: make(chan struct{})}

	go func() {
		defer close(p.done)
		// the runner closes the socket after the start, but not when it fails before that
		defer socket.Close() //nolint:errcheck

		_, p.err = s.runner(socket, string(arg)).Run(ctx, s.recordEvent, nil)
	}()

	return p, nil
}

// runner describes the process: what it may do on the node, and where its limits and logs are.
func (s *Server) runner(socket *os.File, arg string) runner.Runner {
	dropped := capability.AllCapabilitiesSetLowercase()
	delete(dropped, capNetRaw)

	return process.NewRunner(
		false,
		&runner.Args{
			ID:          logID,
			ProcessArgs: []string{s.path, arg},
		},
		runner.WithLoggingManager(s.logging),
		runner.WithStdinSocket(socket),
		runner.WithUID(constants.DiagnosticsUserID),
		runner.WithGID(constants.DiagnosticsUserID),
		runner.WithDroppedCapabilities(dropped),
		runner.WithAmbientCapabilities(capNetRaw),
		runner.WithSelinuxLabel(selabel.Diagnostics()),
		runner.WithCgroupPath(path.Join(s.cgroup, uuid.NewString())),
	)
}

func (s *Server) recordEvent(_ events.ServiceState, message string, args ...any) {
	s.logger.Debug("diagnostics process", zap.String("event", fmt.Sprintf(message, args...)))
}

// explain adds how the process ended to an error that says only that the connection to it is gone.
func (p *checkProcess) explain(err error) error {
	if status.Code(err) != codes.Unavailable {
		return err
	}

	select {
	case <-p.done:
	case <-time.After(exitTimeout):
		return err
	}

	if p.err == nil {
		return err
	}

	return status.Errorf(codes.Unavailable, "the diagnostics process failed: %v", p.err)
}

// stop ends the process and waits until it is gone.
func (p *checkProcess) stop() {
	p.client.Close() //nolint:errcheck
	// the client closes the connection only if it has dialed it
	p.conn.Close() //nolint:errcheck
	p.cancel()

	<-p.done
}

// socketPair returns a connection and the file of its other end, for a child process.
func socketPair() (net.Conn, *os.File, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("creating a socket pair: %w", err)
	}

	ours := os.NewFile(uintptr(fds[0]), "diagnostics-machined")
	theirs := os.NewFile(uintptr(fds[1]), "diagnostics-process")

	// FileConn duplicates the descriptor
	defer ours.Close() //nolint:errcheck

	conn, err := net.FileConn(ours)
	if err != nil {
		theirs.Close() //nolint:errcheck

		return nil, nil, fmt.Errorf("wrapping the socket: %w", err)
	}

	return conn, theirs, nil
}

// dialOnce returns a gRPC dialer for a connection that exists already and cannot be made again.
func dialOnce(conn net.Conn) func(context.Context, string) (net.Conn, error) {
	conns := make(chan net.Conn, 1)
	conns <- conn

	return func(context.Context, string) (net.Conn, error) {
		select {
		case c := <-conns:
			return c, nil
		default:
			return nil, errors.New("the diagnostics process closed its connection")
		}
	}
}
