// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package diagnostics

import (
	"context"
	"math"
	"math/rand/v2"
	"net"
	"net/netip"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// tracerouteParams are the checked parameters of a traceroute request.
type tracerouteParams struct {
	maxHops int
	probes  int
	timeout time.Duration
	port    int
	source  netip.Addr
}

func parseTracerouteRequest(req *diagnostics.TracerouteRequest) (tracerouteParams, error) {
	var (
		p   tracerouteParams
		err error
		v   uint32
	)

	if v, err = uintOr("max_hops", req.GetMaxHops(), defaultMaxHops, maxMaxHops); err != nil {
		return p, err
	}

	p.maxHops = int(v)

	if v, err = uintOr("probes", req.GetProbes(), defaultProbes, maxProbes); err != nil {
		return p, err
	}

	p.probes = int(v)

	if v, err = uintOr("port", req.GetPort(), defaultUDPPort, maxUDPPort); err != nil {
		return p, err
	}

	p.port = int(v)

	if last := p.port + p.maxHops*p.probes - 1; req.GetProtocol() == diagnostics.TracerouteProtocol_TRACEROUTE_PROTOCOL_UDP && last > maxUDPPort {
		return p, status.Errorf(codes.InvalidArgument,
			"port %d is too high: %d hops with %d probes each need ports up to %d, and the last port is %d", p.port, p.maxHops, p.probes, last, maxUDPPort)
	}

	if p.timeout, err = durationOr("timeout", req.GetTimeout(), defaultProbeTimeout, time.Millisecond, maxProbeTimeout); err != nil {
		return p, err
	}

	if p.source, err = parseSource(req.GetSource()); err != nil {
		return p, err
	}

	return p, nil
}

// prober sends one probe with the given TTL and waits for the answer.
type prober interface {
	probe(ttl, seq int, timeout time.Duration) (probe *diagnostics.TracerouteProbe, reached, unreachable bool)
	Close() error
}

// Traceroute implements diagnostics.DiagnosticsServer.
//
// It sends the probes one after another. Every hop is sent to the client as
// soon as its probes are answered or timed out. The trace ends at the target,
// at a destination unreachable message, or after max_hops.
//
//nolint:gocyclo,cyclop // a flat sequence of checks reads better than helpers split apart
func (s *Service) Traceroute(req *diagnostics.TracerouteRequest, srv diagnostics.Diagnostics_TracerouteServer) error {
	ctx := srv.Context()

	p, err := parseTracerouteRequest(req)
	if err != nil {
		return err
	}

	dst, err := s.resolveTarget(ctx, req.GetTarget(), req.GetFamily(), p.source)
	if err != nil {
		return err
	}

	icmpConn, err := listenICMP(ctx, dst.Is6(), req.GetInterface(), p.source)
	if err != nil {
		return err
	}

	var pr prober

	switch req.GetProtocol() {
	case diagnostics.TracerouteProtocol_TRACEROUTE_PROTOCOL_ICMP:
		pr = &icmpProber{conn: icmpConn, dst: dst, id: rand.IntN(math.MaxUint16) + 1}
	case diagnostics.TracerouteProtocol_TRACEROUTE_PROTOCOL_UDP:
		pr, err = newUDPProber(ctx, icmpConn, dst, p.port, req.GetInterface(), p.source)
		if err != nil {
			icmpConn.Close() //nolint:errcheck

			return err
		}
	default:
		icmpConn.Close() //nolint:errcheck

		return status.Errorf(codes.InvalidArgument, "unknown traceroute protocol %v", req.GetProtocol())
	}

	defer pr.Close() //nolint:errcheck

	stop := context.AfterFunc(ctx, func() { pr.Close() }) //nolint:errcheck
	defer stop()

	if err = srv.Send(&diagnostics.TracerouteResponse{Event: &diagnostics.TracerouteResponse_Start{Start: &diagnostics.TracerouteStart{
		Target:   req.GetTarget(),
		Address:  dst.String(),
		MaxHops:  uint32(p.maxHops),
		Protocol: req.GetProtocol(),
	}}}); err != nil {
		return sendError(err)
	}

	seq := 0

	for ttl := 1; ttl <= p.maxHops; ttl++ {
		hop := &diagnostics.TracerouteHop{Ttl: uint32(ttl)}
		stopAfterHop := false

		for range p.probes {
			if err = ctx.Err(); err != nil {
				return status.FromContextError(err).Err()
			}

			probe, reached, unreachable := pr.probe(ttl, seq, p.timeout)
			seq++

			hop.Probes = append(hop.Probes, probe)
			hop.Reached = hop.Reached || reached
			stopAfterHop = stopAfterHop || reached || unreachable
		}

		if err = srv.Send(&diagnostics.TracerouteResponse{Event: &diagnostics.TracerouteResponse_Hop{Hop: hop}}); err != nil {
			return sendError(err)
		}

		if stopAfterHop {
			break
		}
	}

	return nil
}

// icmpProber sends ICMP echo requests.
type icmpProber struct {
	conn *icmpConn
	dst  netip.Addr
	id   int
}

func (p *icmpProber) Close() error {
	return p.conn.Close()
}

// probe sends one echo request with the given TTL and waits for its answer.
//
//nolint:gocyclo,cyclop // a flat sequence of checks reads better than helpers split apart
func (p *icmpProber) probe(ttl, seq int, timeout time.Duration) (*diagnostics.TracerouteProbe, bool, bool) {
	// Sequence numbers of the echo requests start from 1, as ping's do.
	seq++

	if err := p.conn.setTTL(ttl); err != nil {
		return &diagnostics.TracerouteProbe{Icmp: "setting the TTL: " + err.Error()}, false, false
	}

	sentAt := time.Now()

	if err := p.conn.send(&icmp.Message{
		Type: echoRequestType(p.dst.Is6()),
		Body: &icmp.Echo{ID: p.id, Seq: seq},
	}, p.dst); err != nil {
		return &diagnostics.TracerouteProbe{Icmp: "sending: " + err.Error()}, false, false
	}

	return awaitProbe(p.conn, sentAt, timeout, func(pkt icmpPacket) bool {
		if isEchoReply(pkt.msg) {
			echo, ok := pkt.msg.Body.(*icmp.Echo)

			return ok && echo.ID == p.id && echo.Seq == seq
		}

		inner, ok := quotedPacket(pkt.msg)
		if !ok {
			return false
		}

		id, qseq, ok := inner.quotedEcho()

		return ok && id == p.id && qseq == seq && inner.dst == p.dst
	}, func(pkt icmpPacket) (bool, bool) {
		if isEchoReply(pkt.msg) {
			return true, false
		}

		return false, isDestinationUnreachable(pkt.msg)
	})
}

// udpProber sends UDP datagrams to growing port numbers and learns about them
// from the ICMP errors they cause.
type udpProber struct {
	icmp      *icmpConn
	udp       net.PacketConn
	p4        *ipv4.PacketConn
	p6        *ipv6.PacketConn
	dst       netip.Addr
	basePort  int
	localPort int
}

func newUDPProber(ctx context.Context, icmpConn *icmpConn, dst netip.Addr, basePort int, iface string, source netip.Addr) (*udpProber, error) {
	network, laddr := "udp4", "0.0.0.0:0"
	if dst.Is6() {
		network, laddr = "udp6", "[::]:0"
	}

	if source.IsValid() {
		laddr = netip.AddrPortFrom(source, 0).String()
	}

	lc := net.ListenConfig{Control: bindToDevice(iface)}

	conn, err := lc.ListenPacket(ctx, network, laddr)
	if err != nil {
		return nil, socketError("opening a UDP socket", iface, source, err)
	}

	p := &udpProber{icmp: icmpConn, udp: conn, dst: dst, basePort: basePort}

	if udpAddr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		p.localPort = udpAddr.Port
	}

	if dst.Is6() {
		p.p6 = ipv6.NewPacketConn(conn)
	} else {
		p.p4 = ipv4.NewPacketConn(conn)
	}

	return p, nil
}

func (p *udpProber) Close() error {
	p.udp.Close() //nolint:errcheck

	return p.icmp.Close()
}

func (p *udpProber) probe(ttl, seq int, timeout time.Duration) (*diagnostics.TracerouteProbe, bool, bool) {
	var err error

	if p.p6 != nil {
		err = p.p6.SetHopLimit(ttl)
	} else {
		err = p.p4.SetTTL(ttl)
	}

	if err != nil {
		return &diagnostics.TracerouteProbe{Icmp: "setting the TTL: " + err.Error()}, false, false
	}

	port := p.basePort + seq
	sentAt := time.Now()

	if _, err = p.udp.WriteTo(make([]byte, 32), net.UDPAddrFromAddrPort(netip.AddrPortFrom(p.dst, uint16(port)))); err != nil {
		return &diagnostics.TracerouteProbe{Icmp: "sending: " + err.Error()}, false, false
	}

	return awaitProbe(p.icmp, sentAt, timeout, func(pkt icmpPacket) bool {
		inner, ok := quotedPacket(pkt.msg)
		if !ok {
			return false
		}

		srcPort, dstPort, ok := inner.quotedUDP()

		return ok && srcPort == p.localPort && dstPort == port && inner.dst == p.dst
	}, func(pkt icmpPacket) (bool, bool) {
		if isPortUnreachable(pkt.msg) {
			return true, false
		}

		return false, isDestinationUnreachable(pkt.msg)
	})
}

// awaitProbe reads ICMP messages until one matches the probe or the timeout passes.
// classify tells whether the matching message means the target was reached, or
// that it cannot be reached at all.
func awaitProbe(
	conn *icmpConn,
	sentAt time.Time,
	timeout time.Duration,
	matches func(icmpPacket) bool,
	classify func(icmpPacket) (reached, unreachable bool),
) (*diagnostics.TracerouteProbe, bool, bool) {
	deadline := sentAt.Add(timeout)

	for {
		pkt, err := conn.read(deadline)
		if err != nil {
			if isTimeout(err) {
				return &diagnostics.TracerouteProbe{Timeout: true}, false, false
			}

			return &diagnostics.TracerouteProbe{Icmp: "receiving: " + err.Error()}, false, false
		}

		if pkt.msg == nil || !matches(pkt) {
			continue
		}

		reached, unreachable := classify(pkt)

		return &diagnostics.TracerouteProbe{
			From: pkt.from.String(),
			Rtt:  durationpb.New(pkt.received.Sub(sentAt)),
			Icmp: describeICMP(pkt.msg),
		}, reached, unreachable
	}
}
