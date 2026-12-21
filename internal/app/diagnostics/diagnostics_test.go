// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package diagnostics //nolint:testpackage // tests the parsers and matchers of the probes

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// fakeStream collects what a server-streaming method sends.
type fakeStream[T any] struct {
	grpc.ServerStream

	ctx  context.Context //nolint:containedctx
	sent []*T
}

func newFakeStream[T any](t *testing.T) *fakeStream[T] {
	return &fakeStream[T]{ctx: t.Context()}
}

func (s *fakeStream[T]) Context() context.Context { return s.ctx }

func (s *fakeStream[T]) Send(msg *T) error {
	s.sent = append(s.sent, msg)

	return nil
}

func TestParsePingRequest(t *testing.T) {
	t.Parallel()

	p, err := parsePingRequest(&diagnostics.PingRequest{})
	require.NoError(t, err)
	assert.Equal(t, defaultPingCount, p.count)
	assert.Equal(t, defaultPingInterval, p.interval)
	assert.Equal(t, defaultProbeTimeout, p.timeout)
	assert.Equal(t, defaultPingSize, p.size)

	for _, req := range []*diagnostics.PingRequest{
		{Count: maxPingCount + 1},
		{Size: maxPingSize + 1},
		{Interval: durationpb.New(10 * time.Millisecond)},
		{Timeout: durationpb.New(time.Hour)},
		{Ttl: 256},
		{Source: "not-an-address"},
	} {
		_, err := parsePingRequest(req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "request %v", req)
	}
}

func TestParseTracerouteRequest(t *testing.T) {
	t.Parallel()

	p, err := parseTracerouteRequest(&diagnostics.TracerouteRequest{})
	require.NoError(t, err)
	assert.Equal(t, defaultMaxHops, p.maxHops)
	assert.Equal(t, defaultProbes, p.probes)
	assert.Equal(t, defaultUDPPort, p.port)

	// 30 hops with 3 probes need 90 ports, which do not fit above 65500.
	_, err = parseTracerouteRequest(&diagnostics.TracerouteRequest{Port: 65500})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	// ICMP probes do not use ports.
	_, err = parseTracerouteRequest(&diagnostics.TracerouteRequest{Port: 65500, Protocol: diagnostics.TracerouteProtocol_TRACEROUTE_PROTOCOL_ICMP})
	assert.NoError(t, err)

	_, err = parseTracerouteRequest(&diagnostics.TracerouteRequest{MaxHops: maxMaxHops + 1})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestResolveTarget(t *testing.T) {
	t.Parallel()

	s := &Service{lookup: func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if host != "node.example" {
			return nil, errors.New("no such host")
		}

		if network == "ip6" {
			return []netip.Addr{netip.MustParseAddr("2001:db8::1")}, nil
		}

		return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
	}}

	ctx := t.Context()
	anyFamily := diagnostics.AddressFamily_ADDRESS_FAMILY_ANY

	addr, err := s.resolveTarget(ctx, "198.51.100.7", anyFamily, netip.Addr{})
	require.NoError(t, err)
	assert.Equal(t, "198.51.100.7", addr.String())

	addr, err = s.resolveTarget(ctx, "node.example", anyFamily, netip.Addr{})
	require.NoError(t, err)
	assert.Equal(t, "192.0.2.1", addr.String())

	addr, err = s.resolveTarget(ctx, "node.example", diagnostics.AddressFamily_ADDRESS_FAMILY_IPV6, netip.Addr{})
	require.NoError(t, err)
	assert.Equal(t, "2001:db8::1", addr.String())

	// The family of the source address decides.
	addr, err = s.resolveTarget(ctx, "node.example", anyFamily, netip.MustParseAddr("fd00::2"))
	require.NoError(t, err)
	assert.Equal(t, "2001:db8::1", addr.String())

	_, err = s.resolveTarget(ctx, "192.0.2.9", diagnostics.AddressFamily_ADDRESS_FAMILY_IPV6, netip.Addr{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	_, err = s.resolveTarget(ctx, "missing.example", anyFamily, netip.Addr{})
	assert.Equal(t, codes.NotFound, status.Code(err))

	_, err = s.resolveTarget(ctx, "", anyFamily, netip.Addr{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

// ipv4Packet builds an IPv4 header in front of payload.
func ipv4Packet(t *testing.T, protocol int, src, dst string, ttl int, payload []byte) []byte {
	t.Helper()

	h := &ipv4.Header{
		Version:  ipv4.Version,
		Len:      ipv4.HeaderLen,
		TotalLen: ipv4.HeaderLen + len(payload),
		TTL:      ttl,
		Protocol: protocol,
		Src:      netip.MustParseAddr(src).AsSlice(),
		Dst:      netip.MustParseAddr(dst).AsSlice(),
	}

	b, err := h.Marshal()
	require.NoError(t, err)

	return append(b, payload...)
}

func TestStripIPv4Header(t *testing.T) {
	t.Parallel()

	echo, err := (&icmp.Message{Type: ipv4.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 7, Seq: 1}}).Marshal(nil)
	require.NoError(t, err)

	data, ttl := stripIPv4Header(ipv4Packet(t, protocolICMP, "192.0.2.1", "192.0.2.2", 61, echo))
	assert.Equal(t, echo, data)
	assert.Equal(t, 61, ttl)

	// A message without the header passes unchanged.
	data, ttl = stripIPv4Header(echo)
	assert.Equal(t, echo, data)
	assert.Zero(t, ttl)
}

func TestQuotedEcho(t *testing.T) {
	t.Parallel()

	for _, v6 := range []bool{false, true} {
		request, err := (&icmp.Message{Type: echoRequestType(v6), Body: &icmp.Echo{ID: 4242, Seq: 17}}).Marshal(nil)
		require.NoError(t, err)

		var (
			quoted []byte
			errMsg *icmp.Message
			proto  int
		)

		if v6 {
			quoted = make([]byte, ipv6.HeaderLen, ipv6.HeaderLen+len(request))
			quoted[0] = 6 << 4
			quoted[6] = protocolICMPv6
			copy(quoted[24:40], netip.MustParseAddr("2001:db8::9").AsSlice())
			quoted = append(quoted, request...)
			errMsg = &icmp.Message{Type: ipv6.ICMPTypeTimeExceeded, Body: &icmp.TimeExceeded{Data: quoted}}
			proto = protocolICMPv6
		} else {
			quoted = ipv4Packet(t, protocolICMP, "192.0.2.2", "192.0.2.9", 1, request)
			errMsg = &icmp.Message{Type: ipv4.ICMPTypeTimeExceeded, Body: &icmp.TimeExceeded{Data: quoted}}
			proto = protocolICMP
		}

		// Round-trip through the wire format, as the socket delivers it.
		b, err := errMsg.Marshal(nil)
		require.NoError(t, err)

		parsed, err := icmp.ParseMessage(proto, b)
		require.NoError(t, err)

		inner, ok := quotedPacket(parsed)
		require.True(t, ok, "v6=%v", v6)

		id, seq, ok := inner.quotedEcho()
		require.True(t, ok)
		assert.Equal(t, 4242, id)
		assert.Equal(t, 17, seq)
		assert.Equal(t, "time exceeded", describeICMP(parsed))

		_, _, ok = inner.quotedUDP()
		assert.False(t, ok)
	}
}

func TestQuotedUDP(t *testing.T) {
	t.Parallel()

	udp := make([]byte, 8)
	binary.BigEndian.PutUint16(udp[0:2], 40000)
	binary.BigEndian.PutUint16(udp[2:4], 33437)

	msg := &icmp.Message{
		Type: ipv4.ICMPTypeDestinationUnreachable,
		Code: 3,
		Body: &icmp.DstUnreach{Data: ipv4Packet(t, protocolUDP, "192.0.2.2", "192.0.2.9", 1, udp)},
	}

	inner, ok := quotedPacket(msg)
	require.True(t, ok)
	assert.Equal(t, "192.0.2.9", inner.dst.String())

	src, dst, ok := inner.quotedUDP()
	require.True(t, ok)
	assert.Equal(t, 40000, src)
	assert.Equal(t, 33437, dst)
	assert.True(t, isPortUnreachable(msg))
	assert.True(t, isDestinationUnreachable(msg))
	assert.Equal(t, "port unreachable", describeICMP(msg))

	// A truncated quote is not a packet.
	_, ok = parseQuoted([]byte{0x45, 0, 0})
	assert.False(t, ok)
}

func TestDescribeICMP(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "host unreachable", describeICMP(&icmp.Message{Type: ipv4.ICMPTypeDestinationUnreachable, Code: 1}))
	assert.Equal(t, "administratively prohibited", describeICMP(&icmp.Message{Type: ipv4.ICMPTypeDestinationUnreachable, Code: 13}))
	assert.Equal(t, "address unreachable", describeICMP(&icmp.Message{Type: ipv6.ICMPTypeDestinationUnreachable, Code: 3}))
	assert.Equal(t, "port unreachable", describeICMP(&icmp.Message{Type: ipv6.ICMPTypeDestinationUnreachable, Code: 4}))
	assert.Equal(t, "packet too big", describeICMP(&icmp.Message{Type: ipv6.ICMPTypePacketTooBig}))
}

func TestRTTStats(t *testing.T) {
	t.Parallel()

	var s rttStats

	s.sent = 4

	for _, ms := range []int{10, 20, 30} {
		s.add(time.Duration(ms) * time.Millisecond)
	}

	summary := s.summary()
	assert.EqualValues(t, 4, summary.GetSent())
	assert.EqualValues(t, 3, summary.GetReceived())
	assert.Equal(t, 10*time.Millisecond, summary.GetRttMin().AsDuration())
	assert.Equal(t, 20*time.Millisecond, summary.GetRttAvg().AsDuration())
	assert.Equal(t, 30*time.Millisecond, summary.GetRttMax().AsDuration())
	assert.InDelta(t, float64(8165*time.Microsecond), float64(summary.GetRttStddev().AsDuration()), float64(time.Microsecond))

	empty := (&rttStats{sent: 2}).summary()
	assert.Zero(t, empty.GetReceived())
	assert.Nil(t, empty.GetRttAvg())
}

// skipWithoutRawSockets skips a test that needs CAP_NET_RAW.
func skipWithoutRawSockets(t *testing.T) {
	t.Helper()

	conn, err := listenICMP(t.Context(), false, "", netip.Addr{})
	if err != nil {
		if errors.Is(err, syscall.EPERM) || status.Code(err) == codes.Internal {
			t.Skipf("raw ICMP sockets are not permitted here: %v", err)
		}

		require.NoError(t, err)
	}

	require.NoError(t, conn.Close())
}

func TestPingLoopback(t *testing.T) {
	t.Parallel()
	skipWithoutRawSockets(t)

	s := NewService(nil)
	stream := newFakeStream[diagnostics.PingResponse](t)

	require.NoError(t, s.Ping(&diagnostics.PingRequest{
		Target:   "127.0.0.1",
		Count:    3,
		Interval: durationpb.New(minPingInterval),
	}, stream))

	require.Len(t, stream.sent, 5)
	assert.Equal(t, "127.0.0.1", stream.sent[0].GetStart().GetAddress())

	for i, resp := range stream.sent[1:4] {
		reply := resp.GetReply()
		require.NotNil(t, reply)
		assert.EqualValues(t, i+1, reply.GetSequence())
		assert.False(t, reply.GetTimeout())
		assert.Empty(t, reply.GetError())
		assert.Equal(t, "127.0.0.1", reply.GetFrom())
		assert.Positive(t, reply.GetTtl())
		assert.EqualValues(t, 8+defaultPingSize, reply.GetBytes())
	}

	summary := stream.sent[4].GetSummary()
	assert.EqualValues(t, 3, summary.GetSent())
	assert.EqualValues(t, 3, summary.GetReceived())
}

func TestTracerouteLoopback(t *testing.T) {
	t.Parallel()
	skipWithoutRawSockets(t)

	for _, protocol := range []diagnostics.TracerouteProtocol{
		diagnostics.TracerouteProtocol_TRACEROUTE_PROTOCOL_UDP,
		diagnostics.TracerouteProtocol_TRACEROUTE_PROTOCOL_ICMP,
	} {
		t.Run(protocol.String(), func(t *testing.T) {
			t.Parallel()

			s := NewService(nil)
			stream := newFakeStream[diagnostics.TracerouteResponse](t)

			require.NoError(t, s.Traceroute(&diagnostics.TracerouteRequest{
				Target:   "127.0.0.1",
				Protocol: protocol,
				Probes:   2,
				// A port nobody listens on, away from those other tests may use.
				Port: 47000,
			}, stream))

			// The loopback address is the first hop.
			require.Len(t, stream.sent, 2)

			hop := stream.sent[1].GetHop()
			require.NotNil(t, hop)
			assert.EqualValues(t, 1, hop.GetTtl())
			assert.True(t, hop.GetReached())
			require.Len(t, hop.GetProbes(), 2)

			for _, probe := range hop.GetProbes() {
				assert.Equal(t, "127.0.0.1", probe.GetFrom())
				assert.False(t, probe.GetTimeout())
			}
		})
	}
}
