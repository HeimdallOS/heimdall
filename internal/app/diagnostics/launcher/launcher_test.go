// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package launcher //nolint:testpackage // replaces the path and the cgroup of the process

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	diagnosticsapp "github.com/siderolabs/talos/internal/app/diagnostics"
	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime/logging"
	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// TestMain lets a copy of the test binary act as the diagnostics process, and as one that crashes.
func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "diagnostics":
		diagnosticsapp.Main()
	case "crashing":
		panic("crash of the test process")
	default:
		os.Exit(m.Run())
	}
}

// newServer returns a server that starts a copy of the test binary with the given name.
func newServer(t *testing.T, name string, nameservers diagnosticsapp.NameserversFunc) *Server {
	t.Helper()

	if os.Getuid() != 0 {
		t.Skip("starting a process as another user needs root")
	}

	dir := t.TempDir()

	// the process runs as another user, which has to reach the file
	for d := dir; d != os.TempDir() && d != "/"; d = filepath.Dir(d) {
		require.NoError(t, os.Chmod(d, 0o755))
	}

	self, err := os.Executable()
	require.NoError(t, err)

	binary, err := os.ReadFile(self)
	require.NoError(t, err)

	s := New(logging.NewFileLoggingManager(dir), zaptest.NewLogger(t), nameservers)
	s.path = filepath.Join(dir, name)
	// a cgroup without limits: the environment of the tests may not have the controllers for them
	s.cgroup = "/diagnostics-test"

	require.NoError(t, os.WriteFile(s.path, binary, 0o755))

	return s
}

// fakeStream collects the messages sent to a client.
type fakeStream[Resp any] struct {
	grpc.ServerStream

	ctx    context.Context //nolint:containedctx
	sent   []*Resp
	onSend func()
}

func (f *fakeStream[Resp]) Context() context.Context { return f.ctx }

func (f *fakeStream[Resp]) Send(resp *Resp) error {
	f.sent = append(f.sent, resp)

	if f.onSend != nil {
		f.onSend()
	}

	return nil
}

func TestPingRunsWithoutRoot(t *testing.T) {
	t.Parallel()

	s := newServer(t, "diagnostics", nil)
	stream := &fakeStream[diagnostics.PingResponse]{ctx: t.Context()}

	require.NoError(t, s.Ping(&diagnostics.PingRequest{Target: "127.0.0.1", Count: 1}, stream))
	require.Len(t, stream.sent, 3, "start, reply and summary")
	assert.EqualValues(t, 1, stream.sent[2].GetSummary().GetReceived())
}

func TestResolveAsksTheResolversOfTheNode(t *testing.T) {
	t.Parallel()

	conn, err := (&net.ListenConfig{}).ListenPacket(t.Context(), "udp", "127.0.0.1:0")
	require.NoError(t, err)

	server := &dns.Server{PacketConn: conn, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		w.WriteMsg(new(dns.Msg).SetReply(req)) //nolint:errcheck
	})}

	go server.ActivateAndServe() //nolint:errcheck

	t.Cleanup(func() { conn.Close() }) //nolint:errcheck

	addr := netip.MustParseAddrPort(conn.LocalAddr().String())

	s := newServer(t, "diagnostics", func(context.Context) ([]diagnosticsapp.Nameserver, error) {
		return []diagnosticsapp.Nameserver{{Addr: addr.Addr(), Port: addr.Port()}}, nil
	})
	stream := &fakeStream[diagnostics.ResolveResponse]{ctx: t.Context()}

	require.NoError(t, s.Resolve(&diagnostics.ResolveRequest{Name: "app.example", Types: []string{"A"}}, stream))
	require.Len(t, stream.sent, 1)
	assert.Equal(t, addr.String(), stream.sent[0].GetServer())
	assert.Empty(t, stream.sent[0].GetError())
}

func TestResolveReportsUnreadableResolvers(t *testing.T) {
	t.Parallel()

	s := New(nil, zaptest.NewLogger(t), func(context.Context) ([]diagnosticsapp.Nameserver, error) {
		return nil, errors.New("no state")
	})

	err := s.Resolve(&diagnostics.ResolveRequest{Name: "app.example"}, &fakeStream[diagnostics.ResolveResponse]{ctx: t.Context()})
	assert.Equal(t, codes.Internal, status.Code(err))
	assert.ErrorContains(t, err, "no state")
}

func TestStatusOfTheCheckReachesTheClient(t *testing.T) {
	t.Parallel()

	s := newServer(t, "diagnostics", nil)

	err := s.Ping(&diagnostics.PingRequest{}, &fakeStream[diagnostics.PingResponse]{ctx: t.Context()})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestCrashFailsOnlyItsRequest(t *testing.T) {
	t.Parallel()

	s := newServer(t, "crashing", nil)

	err := s.Ping(&diagnostics.PingRequest{Target: "127.0.0.1", Count: 1}, &fakeStream[diagnostics.PingResponse]{ctx: t.Context()})
	assert.Equal(t, codes.Unavailable, status.Code(err))
	assert.ErrorContains(t, err, "the diagnostics process failed")
}

func TestCancelledRequestEndsTheProcess(t *testing.T) {
	t.Parallel()

	s := newServer(t, "diagnostics", nil)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// Ping returns only after the process has ended
	ended := make(chan error, 1)

	go func() {
		ended <- s.Ping(&diagnostics.PingRequest{Target: "127.0.0.1", Count: 1000}, &fakeStream[diagnostics.PingResponse]{ctx: ctx, onSend: cancel})
	}()

	select {
	case err := <-ended:
		assert.Equal(t, codes.Canceled, status.Code(err))
	case <-time.After(30 * time.Second):
		t.Fatal("the process outlived its request")
	}
}
