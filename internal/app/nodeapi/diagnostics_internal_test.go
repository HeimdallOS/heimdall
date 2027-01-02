// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"google.golang.org/grpc"
	"k8s.io/client-go/kubernetes"

	diagnosticsapi "github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// fakeDiagnostics implements diagnosticsapi.DiagnosticsClient for tests.
type fakeDiagnostics struct {
	diagnosticsapi.DiagnosticsClient // embed for unimplemented methods
	pingReplies                      []*diagnosticsapi.PingResponse
	tracerouteReplies                []*diagnosticsapi.TracerouteResponse
	resolveReplies                   []*diagnosticsapi.ResolveResponse
	traceroute                       *diagnosticsapi.TracerouteRequest
	err                              error
}

func (m *fakeMachine) Diagnostics() diagnosticsapi.DiagnosticsClient {
	if m.diagnosticsClient == nil {
		return nil
	}

	return m.diagnosticsClient
}

// fakePingStream implements grpc.ServerStreamingClient[diagnosticsapi.PingResponse].
type fakePingStream struct {
	grpc.ClientStream
	replies []*diagnosticsapi.PingResponse
	pos     int
	err     error
}

func (s *fakePingStream) Recv() (*diagnosticsapi.PingResponse, error) {
	if s.err != nil {
		return nil, s.err
	}

	if s.pos >= len(s.replies) {
		return nil, io.EOF
	}

	r := s.replies[s.pos]
	s.pos++

	return r, nil
}

func (f *fakeDiagnostics) Ping(_ context.Context, _ *diagnosticsapi.PingRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[diagnosticsapi.PingResponse], error) {
	if f.err != nil {
		return nil, f.err
	}

	return &fakePingStream{replies: f.pingReplies}, nil
}

func TestDiagnosticsPingStreams(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	node.diagnosticsClient = &fakeDiagnostics{
		pingReplies: []*diagnosticsapi.PingResponse{
			{Event: &diagnosticsapi.PingResponse_Start{Start: &diagnosticsapi.PingStart{
				Target: "8.8.8.8", Address: "8.8.8.8", Size: 56,
			}}},
			{Event: &diagnosticsapi.PingResponse_Summary{Summary: &diagnosticsapi.PingSummary{
				Sent: 1, Received: 1,
			}}},
		},
	}
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/diagnostics/cp-1.diagnostics/ping?target=8.8.8.8", "os:operator", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "8.8.8.8")
}

func TestDiagnosticsPingRequiresTarget(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	node.diagnosticsClient = &fakeDiagnostics{}
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/diagnostics/cp-1.diagnostics/ping", "os:operator", ""))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestDiagnosticsRequiresOperatorRole(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	node.diagnosticsClient = &fakeDiagnostics{}
	s := NewServer(node, zaptest.NewLogger(t))

	// readers may not run network checks
	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/diagnostics/cp-1.diagnostics/ping?target=8.8.8.8", "os:reader", ""))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestDiagnosticsAggregatedRoles checks that reader is denied and admin allowed through
// the kube-apiserver aggregated path (verbForSAR must use verbCreate for diagnostics subresources).
func TestDiagnosticsAggregatedRoles(t *testing.T) {
	t.Parallel()
	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	node.diagnosticsClient = &fakeDiagnostics{}
	s := NewServer(node, zaptest.NewLogger(t))
	cluster := fakeCluster("cp-1")
	s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return cluster, nil }

	for check, query := range map[string]string{
		subresourcePing:       "?target=192.0.2.1",
		subresourceTraceroute: "?target=192.0.2.1",
		subresourceResolve:    "?name=example.com",
	} {
		for user, want := range map[string]int{"reader": http.StatusForbidden, "admin": http.StatusOK} {
			t.Run(check+" as "+user, func(t *testing.T) {
				t.Parallel()

				path := "/apis/" + GroupVersion + "/diagnostics/cp-1/" + check + query
				w := serve(t, s, aggregatedRequest(http.MethodGet, path, user, ""))
				assert.Equal(t, want, w.Code, w.Body.String())
			})
		}
	}
}

func TestDiagnosticsRefusesBadParameters(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	node.diagnosticsClient = &fakeDiagnostics{}
	s := NewServer(node, zaptest.NewLogger(t))

	for name, test := range map[string]struct{ query, want string }{
		"no target":                 {"ping", "the parameter target is required"},
		"a count above 32 bits":     {"ping?target=192.0.2.1&count=4294967297", "count must be a number"},
		"a duration without a unit": {"ping?target=192.0.2.1&timeout=5", "timeout must be a duration"},
		"an unknown address family": {"ping?target=192.0.2.1&family=ipx", "family must be any, ipv4 or ipv6"},
		"an unknown trace protocol": {"traceroute?target=192.0.2.1&protocol=tcp", "protocol must be udp or icmp"},
		"no name to resolve":        {"resolve", "the parameter name is required"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/diagnostics/cp-1.diagnostics/"+test.query, "os:operator", ""))
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

			body := decode(t, w)
			assert.Equal(t, "Status", body["kind"])
			assert.Contains(t, body["message"], test.want)
		})
	}
}

func TestDiagnosticsPassesTheTracerouteProtocolOn(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")

	fake := &fakeDiagnostics{}
	node.diagnosticsClient = fake
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/diagnostics/cp-1.diagnostics/traceroute?target=192.0.2.1&protocol=icmp", "os:operator", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, diagnosticsapi.TracerouteProtocol_TRACEROUTE_PROTOCOL_ICMP, fake.traceroute.GetProtocol())
}

func TestDiagnosticsWritesOneJSONMessagePerLine(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	node.diagnosticsClient = &fakeDiagnostics{pingReplies: []*diagnosticsapi.PingResponse{
		{Event: &diagnosticsapi.PingResponse_Start{Start: &diagnosticsapi.PingStart{Target: "192.0.2.1"}}},
		{Event: &diagnosticsapi.PingResponse_Summary{Summary: &diagnosticsapi.PingSummary{Sent: 1, Received: 1}}},
	}}
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/diagnostics/cp-1.diagnostics/ping?target=192.0.2.1", "os:operator", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	require.Len(t, lines, 2)
	assert.JSONEq(t, `{"start":{"target":"192.0.2.1"}}`, lines[0])
	assert.JSONEq(t, `{"summary":{"sent":1,"received":1}}`, lines[1])
}

func TestDiscoveryListsTheNetworkChecks(t *testing.T) {
	t.Parallel()

	s := NewServer(newNode(t, "worker-1", machine.TypeWorker), zaptest.NewLogger(t))
	w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion, "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	for _, check := range []string{"ping", "traceroute", "resolve"} {
		assert.Contains(t, w.Body.String(), `"diagnostics/`+check+`"`)
	}
}

// fakeTracerouteStream implements grpc.ServerStreamingClient[*diagnosticsapi.TracerouteResponse].
type fakeTracerouteStream struct {
	grpc.ClientStream
	replies []*diagnosticsapi.TracerouteResponse
	pos     int
}

func (s *fakeTracerouteStream) Recv() (*diagnosticsapi.TracerouteResponse, error) {
	if s.pos >= len(s.replies) {
		return nil, io.EOF
	}

	r := s.replies[s.pos]
	s.pos++

	return r, nil
}

func (f *fakeDiagnostics) Traceroute(_ context.Context, req *diagnosticsapi.TracerouteRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[diagnosticsapi.TracerouteResponse], error) {
	f.traceroute = req

	return &fakeTracerouteStream{replies: f.tracerouteReplies}, nil
}

// fakeResolveStream implements grpc.ServerStreamingClient[*diagnosticsapi.ResolveResponse].
type fakeResolveStream struct {
	grpc.ClientStream
	replies []*diagnosticsapi.ResolveResponse
	pos     int
}

func (s *fakeResolveStream) Recv() (*diagnosticsapi.ResolveResponse, error) {
	if s.pos >= len(s.replies) {
		return nil, io.EOF
	}

	r := s.replies[s.pos]
	s.pos++

	return r, nil
}

func (f *fakeDiagnostics) Resolve(_ context.Context, _ *diagnosticsapi.ResolveRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[diagnosticsapi.ResolveResponse], error) {
	return &fakeResolveStream{replies: f.resolveReplies}, nil
}
