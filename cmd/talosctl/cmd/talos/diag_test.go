// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos //nolint:testpackage // tests the unexported printers

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// sliceStream replays messages as a server stream.
type sliceStream[T any] struct {
	msgs []*T
}

func (s *sliceStream[T]) Recv() (*T, error) {
	if len(s.msgs) == 0 {
		return nil, io.EOF
	}

	msg := s.msgs[0]
	s.msgs = s.msgs[1:]

	return msg, nil
}

func ms(v float64) *durationpb.Duration {
	return durationpb.New(time.Duration(v * float64(time.Millisecond)))
}

func TestPrintPing(t *testing.T) {
	t.Parallel()

	stream := &sliceStream[diagnostics.PingResponse]{msgs: []*diagnostics.PingResponse{
		{Event: &diagnostics.PingResponse_Start{Start: &diagnostics.PingStart{Target: "gw", Address: "10.5.0.1", Size: 56}}},
		{Event: &diagnostics.PingResponse_Reply{Reply: &diagnostics.PingReply{Sequence: 1, From: "10.5.0.1", Rtt: ms(0.5), Ttl: 64, Bytes: 64}}},
		{Event: &diagnostics.PingResponse_Reply{Reply: &diagnostics.PingReply{Sequence: 2, Timeout: true}}},
		{Event: &diagnostics.PingResponse_Summary{Summary: &diagnostics.PingSummary{
			Sent: 2, Received: 1, RttMin: ms(0.5), RttAvg: ms(0.5), RttMax: ms(0.5), RttStddev: ms(0),
		}}},
	}}

	var out strings.Builder

	require.NoError(t, printPing(&out, stream))
	assert.Equal(t, `PING gw (10.5.0.1) 56 bytes of data.
64 bytes from 10.5.0.1: icmp_seq=1 ttl=64 time=0.500 ms
no reply for icmp_seq=2

--- 10.5.0.1 ping statistics ---
2 packets transmitted, 1 received, 50% packet loss
rtt min/avg/max/mdev = 0.500/0.500/0.500/0.000 ms
`, out.String())

	// No reply at all is an error.
	stream = &sliceStream[diagnostics.PingResponse]{msgs: []*diagnostics.PingResponse{
		{Event: &diagnostics.PingResponse_Start{Start: &diagnostics.PingStart{Target: "gw", Address: "10.5.0.1", Size: 56}}},
		{Event: &diagnostics.PingResponse_Summary{Summary: &diagnostics.PingSummary{Sent: 1}}},
	}}

	assert.ErrorContains(t, printPing(io.Discard, stream), "no reply from 10.5.0.1")
}

func TestFormatHop(t *testing.T) {
	t.Parallel()

	assert.Equal(t, " 1   10.5.0.1  0.400 ms  0.300 ms", formatHop(&diagnostics.TracerouteHop{Ttl: 1, Probes: []*diagnostics.TracerouteProbe{
		{From: "10.5.0.1", Rtt: ms(0.4), Icmp: "time exceeded"},
		{From: "10.5.0.1", Rtt: ms(0.3), Icmp: "time exceeded"},
	}}))

	assert.Equal(t, " 2  * *", formatHop(&diagnostics.TracerouteHop{Ttl: 2, Probes: []*diagnostics.TracerouteProbe{
		{Timeout: true}, {Timeout: true},
	}}))

	assert.Equal(t, " 3   192.0.2.1  1.000 ms  192.0.2.2  2.000 ms [host unreachable]", formatHop(&diagnostics.TracerouteHop{Ttl: 3, Probes: []*diagnostics.TracerouteProbe{
		{From: "192.0.2.1", Rtt: ms(1), Icmp: "time exceeded"},
		{From: "192.0.2.2", Rtt: ms(2), Icmp: "host unreachable"},
	}}))
}

func TestPrintResolve(t *testing.T) {
	t.Parallel()

	stream := &sliceStream[diagnostics.ResolveResponse]{msgs: []*diagnostics.ResolveResponse{
		{Server: "10.5.0.1:53", Type: "A", Rtt: ms(2000), Error: "i/o timeout"},
		{Server: "1.1.1.1:53", Type: "A", Rtt: ms(12), Rcode: "NOERROR", Answered: true, Records: []*diagnostics.ResolveRecord{
			{Name: "example.com.", Type: "A", Ttl: 300, Value: "192.0.2.10"},
		}},
	}}

	var out strings.Builder

	require.NoError(t, printResolve(&out, "example.com", stream))
	assert.Equal(t, `example.com A via 10.5.0.1:53: no response after 2000.000 ms: i/o timeout
example.com A via 1.1.1.1:53: NOERROR in 12.000 ms, used by the node
    example.com.	300	A	192.0.2.10
`, out.String())

	stream = &sliceStream[diagnostics.ResolveResponse]{msgs: []*diagnostics.ResolveResponse{
		{Server: "10.5.0.1:53", Type: "A", Rcode: "SERVFAIL", Rtt: ms(1)},
	}}

	assert.ErrorContains(t, printResolve(io.Discard, "example.com", stream), "no DNS server gave an answer")
}

func TestPrintHTTPCheck(t *testing.T) {
	t.Parallel()

	stream := &sliceStream[diagnostics.HTTPCheckResponse]{msgs: []*diagnostics.HTTPCheckResponse{
		{Event: &diagnostics.HTTPCheckResponse_Step{Step: &diagnostics.HTTPCheckStep{
			Phase: diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_CONNECT, Duration: ms(1), Detail: "192.0.2.10:443",
		}}},
		{Event: &diagnostics.HTTPCheckResponse_Step{Step: &diagnostics.HTTPCheckStep{
			Phase: diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_TLS, Duration: ms(5), Error: "certificate has expired",
			Tls: &diagnostics.TLSInfo{VerifyError: "certificate has expired"},
		}}},
		{Event: &diagnostics.HTTPCheckResponse_Result{Result: &diagnostics.HTTPCheckResult{
			Error: "TLS handshake: certificate has expired", Total: ms(6),
		}}},
	}}

	var out strings.Builder

	err := printHTTPCheck(&out, stream)
	require.ErrorContains(t, err, "the check failed at the TLS handshake: certificate has expired")
	assert.Contains(t, out.String(), "TLS handshake      5.000 ms  FAILED: certificate has expired")
}
