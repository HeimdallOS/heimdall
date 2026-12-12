// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package diagnostics

import (
	"context"
	"math"
	"math/rand/v2"
	"net/netip"
	"time"

	"golang.org/x/net/icmp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// pingParams are the checked parameters of a ping request.
type pingParams struct {
	count    int
	interval time.Duration
	timeout  time.Duration
	size     int
	ttl      int
	source   netip.Addr
}

func parsePingRequest(req *diagnostics.PingRequest) (pingParams, error) {
	var (
		p   pingParams
		err error
		v   uint32
	)

	if v, err = uintOr("count", req.GetCount(), defaultPingCount, maxPingCount); err != nil {
		return p, err
	}

	p.count = int(v)

	if v, err = uintOr("size", req.GetSize(), defaultPingSize, maxPingSize); err != nil {
		return p, err
	}

	p.size = int(v)

	if v, err = uintOr("ttl", req.GetTtl(), 0, math.MaxUint8); err != nil {
		return p, err
	}

	p.ttl = int(v)

	if p.interval, err = durationOr("interval", req.GetInterval(), defaultPingInterval, minPingInterval, maxPingInterval); err != nil {
		return p, err
	}

	if p.timeout, err = durationOr("timeout", req.GetTimeout(), defaultProbeTimeout, time.Millisecond, maxProbeTimeout); err != nil {
		return p, err
	}

	if p.source, err = parseSource(req.GetSource()); err != nil {
		return p, err
	}

	return p, nil
}

// Ping implements diagnostics.DiagnosticsServer.
//
// It sends one echo request at a time and waits for its reply, or for the
// timeout, before the next request is due.
func (s *Service) Ping(req *diagnostics.PingRequest, srv diagnostics.Diagnostics_PingServer) error {
	ctx := srv.Context()

	p, err := parsePingRequest(req)
	if err != nil {
		return err
	}

	dst, err := s.resolveTarget(ctx, req.GetTarget(), req.GetFamily(), p.source)
	if err != nil {
		return err
	}

	conn, err := openPingSocket(ctx, dst.Is6(), req.GetInterface(), p)
	if err != nil {
		return err
	}

	defer conn.Close() //nolint:errcheck

	// A client that goes away should not keep the socket waiting for a reply.
	stop := context.AfterFunc(ctx, func() { conn.Close() }) //nolint:errcheck
	defer stop()

	if err = srv.Send(&diagnostics.PingResponse{Event: &diagnostics.PingResponse_Start{Start: &diagnostics.PingStart{
		Target:  req.GetTarget(),
		Address: dst.String(),
		Size:    uint32(p.size),
	}}}); err != nil {
		return sendError(err)
	}

	stats, err := sendEchoRequests(ctx, srv, conn, dst, p)
	if err != nil {
		return err
	}

	return sendError(srv.Send(&diagnostics.PingResponse{Event: &diagnostics.PingResponse_Summary{Summary: stats.summary()}}))
}

// openPingSocket opens the raw ICMP socket of a ping and sets the TTL the request asks for.
func openPingSocket(ctx context.Context, v6 bool, iface string, p pingParams) (*icmpConn, error) {
	conn, err := listenICMP(ctx, v6, iface, p.source)
	if err != nil {
		return nil, err
	}

	if p.ttl == 0 {
		return conn, nil
	}

	if err = conn.setTTL(p.ttl); err != nil {
		conn.Close() //nolint:errcheck

		return nil, status.Error(codes.Internal, err.Error())
	}

	return conn, nil
}

// sendEchoRequests sends the echo requests of a ping one by one, streams every
// reply to the client and returns the round-trip statistics. It stops early
// when the client goes away.
func sendEchoRequests(
	ctx context.Context,
	srv diagnostics.Diagnostics_PingServer,
	conn *icmpConn,
	dst netip.Addr,
	p pingParams,
) (rttStats, error) {
	var stats rttStats

	id := rand.IntN(math.MaxUint16) + 1
	payload := make([]byte, p.size)

	for i := range payload {
		payload[i] = byte(i)
	}

	for seq := 1; seq <= p.count; seq++ {
		sentAt := time.Now()

		reply := pingOnce(conn, dst, id, seq, payload, p.timeout)

		stats.sent++

		if !reply.GetTimeout() && reply.GetError() == "" {
			stats.add(reply.GetRtt().AsDuration())
		}

		if err := srv.Send(&diagnostics.PingResponse{Event: &diagnostics.PingResponse_Reply{Reply: reply}}); err != nil {
			return stats, sendError(err)
		}

		if seq == p.count || !sleepContext(ctx, time.Until(sentAt.Add(p.interval))) {
			break
		}
	}

	return stats, nil
}

// pingOnce sends one echo request and waits for its reply or for an ICMP error about it.
func pingOnce(conn *icmpConn, dst netip.Addr, id, seq int, payload []byte, timeout time.Duration) *diagnostics.PingReply {
	reply := &diagnostics.PingReply{Sequence: uint32(seq)}

	sentAt := time.Now()

	if err := conn.send(&icmp.Message{
		Type: echoRequestType(dst.Is6()),
		Body: &icmp.Echo{ID: id, Seq: seq, Data: payload},
	}, dst); err != nil {
		reply.Error = err.Error()

		return reply
	}

	pkt, err := awaitEcho(conn, id, seq, sentAt.Add(timeout))

	switch {
	case isTimeout(err):
		reply.Timeout = true
	case err != nil:
		reply.Error = err.Error()
	case isEchoReply(pkt.msg):
		reply.From = pkt.from.String()
		reply.Rtt = durationpb.New(pkt.received.Sub(sentAt))
		reply.Ttl = uint32(pkt.ttl)
		reply.Bytes = uint32(pkt.size)
	default:
		reply.From = pkt.from.String()
		reply.Rtt = durationpb.New(pkt.received.Sub(sentAt))
		reply.Error = describeICMP(pkt.msg)
	}

	return reply
}

// awaitEcho reads ICMP messages until the answer to the echo request id/seq
// arrives, or until deadline. The raw socket receives every ICMP message of
// the node, so messages about other requests are skipped.
func awaitEcho(conn *icmpConn, id, seq int, deadline time.Time) (icmpPacket, error) {
	for {
		pkt, err := conn.read(deadline)
		if err != nil {
			return icmpPacket{}, err
		}

		if pkt.msg != nil && answersEcho(pkt.msg, id, seq) {
			return pkt, nil
		}
	}
}

// answersEcho reports whether msg is the echo reply to the request id/seq, or
// an ICMP error message that quotes that request.
func answersEcho(msg *icmp.Message, id, seq int) bool {
	if isEchoReply(msg) {
		echo, ok := msg.Body.(*icmp.Echo)

		return ok && echo.ID == id && echo.Seq == seq
	}

	inner, ok := quotedPacket(msg)
	if !ok {
		return false
	}

	qid, qseq, ok := inner.quotedEcho()

	return ok && qid == id && qseq == seq
}

// rttStats accumulates round-trip times.
type rttStats struct {
	sent, received int
	min, max       time.Duration
	sum            float64
	sumSquares     float64
}

func (s *rttStats) add(rtt time.Duration) {
	if s.received == 0 || rtt < s.min {
		s.min = rtt
	}

	if rtt > s.max {
		s.max = rtt
	}

	s.received++
	s.sum += float64(rtt)
	s.sumSquares += float64(rtt) * float64(rtt)
}

func (s *rttStats) summary() *diagnostics.PingSummary {
	summary := &diagnostics.PingSummary{
		Sent:     uint32(s.sent),
		Received: uint32(s.received),
	}

	if s.received == 0 {
		return summary
	}

	n := float64(s.received)
	avg := s.sum / n
	variance := max(s.sumSquares/n-avg*avg, 0)

	summary.RttMin = durationpb.New(s.min)
	summary.RttAvg = durationpb.New(time.Duration(avg))
	summary.RttMax = durationpb.New(s.max)
	summary.RttStddev = durationpb.New(time.Duration(math.Sqrt(variance)))

	return summary
}

// sleepContext waits for d and reports whether ctx is still alive afterwards.
func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}

	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
