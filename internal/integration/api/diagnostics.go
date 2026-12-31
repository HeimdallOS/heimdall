// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api

package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/siderolabs/talos/internal/integration/base"
	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	configmachine "github.com/siderolabs/talos/pkg/machinery/config/machine"
	networkres "github.com/siderolabs/talos/pkg/machinery/resources/network"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

// DiagnosticsSuite verifies the heimdall.diagnostics.Diagnostics API: the network
// checks run from a node against the other nodes of the cluster.
type DiagnosticsSuite struct {
	base.APISuite

	ctx       context.Context //nolint:containedctx
	ctxCancel context.CancelFunc

	node    string
	nodeCtx context.Context //nolint:containedctx
	// peer is another node of the cluster, or the node itself in a single-node cluster.
	peer string
}

// SuiteName returns the name the integration test runner lists the suite under.
func (suite *DiagnosticsSuite) SuiteName() string {
	return "api.DiagnosticsSuite"
}

// SetupTest picks the node that runs the checks and a peer node to check against.
func (suite *DiagnosticsSuite) SetupTest() {
	suite.ctx, suite.ctxCancel = context.WithTimeout(context.Background(), 2*time.Minute)

	suite.node = suite.RandomDiscoveredNodeInternalIP()
	suite.nodeCtx = client.WithNode(suite.ctx, suite.node)
	suite.peer = suite.node

	for _, ip := range suite.DiscoverNodeInternalIPs(suite.ctx) {
		if ip != suite.node {
			suite.peer = ip

			break
		}
	}

	suite.T().Logf("running diagnostics on node %s against %s", suite.node, suite.peer)
}

// TearDownTest cancels the context of the test.
func (suite *DiagnosticsSuite) TearDownTest() {
	if suite.ctxCancel != nil {
		suite.ctxCancel()
	}
}

// collect reads a diagnostics stream to the end.
func collect[T any](suite *DiagnosticsSuite, stream grpc.ServerStreamingClient[T]) []*T {
	var out []*T

	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return out
		}

		suite.Require().NoError(err)

		out = append(out, msg)
	}
}

// nodeLink returns the name of the link that holds the internal address of the node.
func (suite *DiagnosticsSuite) nodeLink() string {
	addresses, err := safe.StateListAll[*networkres.AddressStatus](suite.nodeCtx, suite.Client.State())
	suite.Require().NoError(err)

	nodeAddr := netip.MustParseAddr(suite.node)

	for addr := range addresses.All() {
		if addr.TypedSpec().Address.Addr() == nodeAddr {
			return addr.TypedSpec().LinkName
		}
	}

	suite.FailNow("no link holds the node address", "node %s", suite.node)

	return ""
}

// TestPing pings the peer node, once through the routes and once from the link of the node address.
func (suite *DiagnosticsSuite) TestPing() {
	for _, iface := range []string{"", suite.nodeLink()} {
		stream, err := suite.Client.DiagnosticsService().Ping(suite.nodeCtx, &diagnostics.PingRequest{
			Target:    suite.peer,
			Count:     3,
			Interval:  durationpb.New(200 * time.Millisecond),
			Interface: iface,
		})
		suite.Require().NoError(err)

		events := collect(suite, stream)
		suite.Require().Len(events, 5, "start, three replies and the summary (interface %q)", iface)

		suite.Assert().Equal(suite.peer, events[0].GetStart().GetAddress())

		for _, event := range events[1:4] {
			reply := event.GetReply()
			suite.Require().NotNil(reply)
			suite.Assert().False(reply.GetTimeout(), "echo request %d from interface %q timed out", reply.GetSequence(), iface)
			suite.Assert().Empty(reply.GetError())
			suite.Assert().Equal(suite.peer, reply.GetFrom())
			suite.Assert().Positive(reply.GetRtt().AsDuration())
		}

		summary := events[4].GetSummary()
		suite.Assert().EqualValues(3, summary.GetSent())
		suite.Assert().EqualValues(3, summary.GetReceived())
	}
}

// TestRunsOutsideInit checks that a request runs in a process of its own, without root and with the
// one capability it needs, and that the process ends with the request.
func (suite *DiagnosticsSuite) TestRunsOutsideInit() {
	processes := func() []*machineapi.ProcessInfo {
		resp, err := suite.Client.Processes(suite.nodeCtx)
		suite.Require().NoError(err)
		suite.Require().Len(resp.GetMessages(), 1)

		var found []*machineapi.ProcessInfo

		for _, p := range resp.GetMessages()[0].GetProcesses() {
			if p.GetCommand() == "diagnostics" {
				found = append(found, p)
			}
		}

		return found
	}

	pingCtx, cancel := context.WithCancel(suite.nodeCtx)
	defer cancel()

	stream, err := suite.Client.DiagnosticsService().Ping(pingCtx, &diagnostics.PingRequest{Target: suite.peer, Count: 100})
	suite.Require().NoError(err)

	_, err = stream.Recv()
	suite.Require().NoError(err)

	found := processes()
	suite.Require().NotEmpty(found, "no diagnostics process while a request runs")

	for property, expected := range map[string]string{
		"status": "Uid:\t54\t54\t54\t54\nGid:\t54\t54\t54\t54\n",
		"cgroup": "0::/system/diagnostics/",
	} {
		suite.Assert().Contains(suite.readProcfs(found[0].GetPid(), property), expected)
	}

	suite.Assert().Contains(
		suite.readProcfs(found[0].GetPid(), "status"),
		"CapPrm:\t0000000000002000\nCapEff:\t0000000000002000\nCapBnd:\t0000000000002000",
	)

	cancel()

	suite.Assert().Eventually(func() bool { return len(processes()) == 0 }, 15*time.Second, 500*time.Millisecond,
		"the diagnostics process outlived its request")
}

func (suite *DiagnosticsSuite) readProcfs(pid int32, property string) string {
	r, err := suite.Client.Read(suite.nodeCtx, fmt.Sprintf("/proc/%d/%s", pid, property))
	suite.Require().NoError(err)

	defer r.Close() //nolint:errcheck

	value, err := io.ReadAll(r)
	suite.Require().NoError(err)

	return string(value)
}

// TestTraceroute traces the route to the peer node, which is one hop away, with both kinds of probes.
func (suite *DiagnosticsSuite) TestTraceroute() {
	for _, protocol := range []diagnostics.TracerouteProtocol{
		diagnostics.TracerouteProtocol_TRACEROUTE_PROTOCOL_UDP,
		diagnostics.TracerouteProtocol_TRACEROUTE_PROTOCOL_ICMP,
	} {
		stream, err := suite.Client.DiagnosticsService().Traceroute(suite.nodeCtx, &diagnostics.TracerouteRequest{
			Target:   suite.peer,
			Protocol: protocol,
			MaxHops:  5,
		})
		suite.Require().NoError(err)

		events := collect(suite, stream)
		suite.Require().Len(events, 2, "the start and one hop (%s)", protocol)

		hop := events[1].GetHop()
		suite.Assert().EqualValues(1, hop.GetTtl())
		suite.Assert().True(hop.GetReached(), "%s probes did not reach %s", protocol, suite.peer)

		for _, probe := range hop.GetProbes() {
			suite.Assert().Equal(suite.peer, probe.GetFrom(), "%s probe", protocol)
		}
	}
}

// TestResolve looks up the registry that the cluster pulls Kubernetes images
// from, through the resolvers of the node.
func (suite *DiagnosticsSuite) TestResolve() {
	stream, err := suite.Client.DiagnosticsService().Resolve(suite.nodeCtx, &diagnostics.ResolveRequest{
		Name:  "registry.k8s.io",
		Types: []string{"A"},
	})
	suite.Require().NoError(err)

	events := collect(suite, stream)
	suite.Require().NotEmpty(events)

	answered := 0

	for _, resp := range events {
		suite.T().Logf("%s %s: rcode %q, %d records, error %q", resp.GetServer(), resp.GetType(), resp.GetRcode(), len(resp.GetRecords()), resp.GetError())

		if resp.GetAnswered() {
			answered++

			suite.Assert().Equal("NOERROR", resp.GetRcode())
			suite.Assert().NotEmpty(resp.GetRecords())
		}
	}

	suite.Assert().Equal(1, answered, "exactly one resolver answers when the servers are asked until one does")
}

// TestHTTPCheck checks the Kubernetes API server of a control plane node: its
// certificate is issued by the cluster CA, which the node does not trust as a root.
func (suite *DiagnosticsSuite) TestHTTPCheck() {
	controlPlane := suite.RandomDiscoveredNodeInternalIP(configmachine.TypeControlPlane)
	endpoint := "https://" + netip.AddrPortFrom(netip.MustParseAddr(controlPlane), 6443).String() + "/version"

	stream, err := suite.Client.DiagnosticsService().HTTPCheck(suite.nodeCtx, &diagnostics.HTTPCheckRequest{Url: endpoint})
	suite.Require().NoError(err)

	events := collect(suite, stream)
	suite.Require().Len(events, 3, "connect, TLS and the result")

	tls := events[1].GetStep().GetTls()
	suite.Assert().False(tls.GetVerified())
	suite.Assert().NotEmpty(tls.GetVerifyError())
	suite.Assert().NotEmpty(tls.GetCertificates())
	suite.Assert().False(events[2].GetResult().GetSuccess())

	stream, err = suite.Client.DiagnosticsService().HTTPCheck(suite.nodeCtx, &diagnostics.HTTPCheckRequest{Url: endpoint, InsecureSkipVerify: true})
	suite.Require().NoError(err)

	events = collect(suite, stream)
	result := events[len(events)-1].GetResult()
	suite.Require().NotNil(result)
	suite.Assert().True(result.GetSuccess(), result.GetError())
	suite.Assert().NotZero(result.GetStatusCode())
	suite.Assert().Equal("HTTP/1.1", result.GetProtocol())
}

// TestReaderIsDenied checks that the os:reader role cannot send traffic from the node.
func (suite *DiagnosticsSuite) TestReaderIsDenied() {
	reader := newRoleClient(suite.ctx, &suite.APISuite, role.Reader)

	stream, err := reader.DiagnosticsService().Ping(suite.nodeCtx, &diagnostics.PingRequest{Target: suite.peer, Count: 1})
	if err == nil {
		_, err = stream.Recv()
	}

	suite.Require().Error(err)
	suite.Assert().Equal(codes.PermissionDenied, client.StatusCode(err))
}

func init() {
	allSuites = append(allSuites, new(DiagnosticsSuite))
}
