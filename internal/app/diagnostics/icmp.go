// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package diagnostics

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// IANA protocol numbers of ICMP, ICMPv6 and UDP.
const (
	protocolICMP   = 1
	protocolUDP    = 17
	protocolICMPv6 = 58
)

// icmpConn is a raw ICMP or ICMPv6 socket. It receives every ICMP message the
// node gets, so callers match the messages to their own probes.
type icmpConn struct {
	conn net.PacketConn
	p4   *ipv4.PacketConn
	p6   *ipv6.PacketConn
	buf  []byte
}

// icmpPacket is a received ICMP message.
type icmpPacket struct {
	msg  *icmp.Message
	from netip.Addr
	// ttl is the TTL or hop limit of the IP packet that carried the message, or zero if unknown.
	ttl int
	// size is the size of the ICMP message in bytes.
	size int
	// received is when the message was read.
	received time.Time
}

// listenICMP opens a raw ICMP socket of the family of dst, bound to iface and
// source when they are set.
func listenICMP(ctx context.Context, v6 bool, iface string, source netip.Addr) (*icmpConn, error) {
	network, laddr := "ip4:icmp", "0.0.0.0"
	if v6 {
		network, laddr = "ip6:ipv6-icmp", "::"
	}

	if source.IsValid() {
		laddr = source.String()
	}

	lc := net.ListenConfig{Control: bindToDevice(iface)}

	conn, err := lc.ListenPacket(ctx, network, laddr)
	if err != nil {
		return nil, socketError("opening a raw ICMP socket", iface, source, err)
	}

	c := &icmpConn{conn: conn, buf: make([]byte, 65536)}

	if v6 {
		c.p6 = ipv6.NewPacketConn(conn)
		err = c.p6.SetControlMessage(ipv6.FlagHopLimit, true)
	} else {
		c.p4 = ipv4.NewPacketConn(conn)
		err = c.p4.SetControlMessage(ipv4.FlagTTL, true)
	}

	if err != nil {
		conn.Close() //nolint:errcheck

		return nil, status.Errorf(codes.Internal, "asking the kernel for the TTL of received packets: %v", err)
	}

	return c, nil
}

// Close closes the socket.
func (c *icmpConn) Close() error {
	if err := c.conn.Close(); err != nil {
		return fmt.Errorf("closing the ICMP socket: %w", err)
	}

	return nil
}

// setTTL sets the TTL (IPv4) or hop limit (IPv6) of the packets sent from now on.
func (c *icmpConn) setTTL(ttl int) error {
	var err error

	if c.p6 != nil {
		err = c.p6.SetHopLimit(ttl)
	} else {
		err = c.p4.SetTTL(ttl)
	}

	if err != nil {
		return fmt.Errorf("setting the TTL to %d: %w", ttl, err)
	}

	return nil
}

// send sends an ICMP message to dst.
func (c *icmpConn) send(msg *icmp.Message, dst netip.Addr) error {
	// The kernel fills in the ICMPv6 checksum of raw sockets, so no pseudo header is needed.
	b, err := msg.Marshal(nil)
	if err != nil {
		return fmt.Errorf("encoding the ICMP message: %w", err)
	}

	if _, err = c.conn.WriteTo(b, &net.IPAddr{IP: dst.AsSlice(), Zone: dst.Zone()}); err != nil {
		return fmt.Errorf("sending to %s: %w", dst, err)
	}

	return nil
}

// read reads the next ICMP message, waiting until deadline. It returns an
// error wrapping os.ErrDeadlineExceeded when nothing arrived in time.
func (c *icmpConn) read(deadline time.Time) (icmpPacket, error) {
	if err := c.conn.SetReadDeadline(deadline); err != nil {
		return icmpPacket{}, fmt.Errorf("setting the read deadline: %w", err)
	}

	var (
		n    int
		ttl  int
		src  net.Addr
		err  error
		data []byte
	)

	proto := protocolICMP

	if c.p6 != nil {
		var cm *ipv6.ControlMessage

		proto = protocolICMPv6

		n, cm, src, err = c.p6.ReadFrom(c.buf)
		if cm != nil {
			ttl = cm.HopLimit
		}

		data = c.buf[:n]
	} else {
		var cm *ipv4.ControlMessage

		n, cm, src, err = c.p4.ReadFrom(c.buf)
		if cm != nil {
			ttl = cm.TTL
		}

		var headerTTL int

		data, headerTTL = stripIPv4Header(c.buf[:n])
		if ttl == 0 {
			ttl = headerTTL
		}
	}

	if err != nil {
		return icmpPacket{}, fmt.Errorf("receiving an ICMP message: %w", err)
	}

	received := time.Now()

	msg, parseErr := icmp.ParseMessage(proto, data)
	if parseErr != nil {
		// Not a well-formed ICMP message: return no message, so the caller reads on.
		msg = nil
	}

	var from netip.Addr

	if ipAddr, ok := src.(*net.IPAddr); ok {
		from, _ = netip.AddrFromSlice(ipAddr.IP)
		from = from.Unmap()
	}

	return icmpPacket{msg: msg, from: from, ttl: ttl, size: len(data), received: received}, nil
}

// stripIPv4Header removes the IPv4 header if the kernel left it in front of the
// ICMP message, and returns the TTL found in it. ICMP types 64 to 79 are not
// assigned, so a first byte of 0x40 to 0x4f marks an IPv4 header.
func stripIPv4Header(b []byte) ([]byte, int) {
	if len(b) < ipv4.HeaderLen || b[0]>>4 != 4 {
		return b, 0
	}

	headerLen := int(b[0]&0x0f) << 2
	if headerLen < ipv4.HeaderLen || headerLen > len(b) {
		return b, 0
	}

	return b[headerLen:], int(b[8])
}

// isTimeout reports whether err is a read deadline.
func isTimeout(err error) bool {
	return errors.Is(err, os.ErrDeadlineExceeded)
}

// innerPacket is the start of the datagram an ICMP error message quotes.
type innerPacket struct {
	protocol int
	dst      netip.Addr
	// payload is the transport header and whatever follows it.
	payload []byte
}

// quotedPacket returns the datagram quoted by an ICMP error message
// (destination unreachable, time exceeded, packet too big, parameter problem).
func quotedPacket(msg *icmp.Message) (innerPacket, bool) {
	var data []byte

	switch body := msg.Body.(type) {
	case *icmp.DstUnreach:
		data = body.Data
	case *icmp.TimeExceeded:
		data = body.Data
	case *icmp.PacketTooBig:
		data = body.Data
	case *icmp.ParamProb:
		data = body.Data
	default:
		return innerPacket{}, false
	}

	return parseQuoted(data)
}

// parseQuoted parses the IP header of a quoted datagram. Extension headers
// of IPv6 are not followed: the probes this package sends carry none.
func parseQuoted(data []byte) (innerPacket, bool) {
	if len(data) < 1 {
		return innerPacket{}, false
	}

	switch data[0] >> 4 {
	case 4:
		if len(data) < ipv4.HeaderLen {
			return innerPacket{}, false
		}

		headerLen := int(data[0]&0x0f) << 2
		if headerLen < ipv4.HeaderLen || headerLen > len(data) {
			return innerPacket{}, false
		}

		dst, _ := netip.AddrFromSlice(data[16:20])

		return innerPacket{protocol: int(data[9]), dst: dst, payload: data[headerLen:]}, true
	case 6:
		if len(data) < ipv6.HeaderLen {
			return innerPacket{}, false
		}

		dst, _ := netip.AddrFromSlice(data[24:40])

		return innerPacket{protocol: int(data[6]), dst: dst, payload: data[ipv6.HeaderLen:]}, true
	default:
		return innerPacket{}, false
	}
}

// quotedEcho returns the identifier and sequence number of a quoted ICMP echo request.
func (p innerPacket) quotedEcho() (id, seq int, ok bool) {
	if p.protocol != protocolICMP && p.protocol != protocolICMPv6 {
		return 0, 0, false
	}

	if len(p.payload) < 8 {
		return 0, 0, false
	}

	if p.payload[0] != byte(ipv4.ICMPTypeEcho) && p.payload[0] != byte(ipv6.ICMPTypeEchoRequest) {
		return 0, 0, false
	}

	return int(binary.BigEndian.Uint16(p.payload[4:6])), int(binary.BigEndian.Uint16(p.payload[6:8])), true
}

// quotedUDP returns the ports of a quoted UDP datagram.
func (p innerPacket) quotedUDP() (srcPort, dstPort int, ok bool) {
	if p.protocol != protocolUDP || len(p.payload) < 4 {
		return 0, 0, false
	}

	return int(binary.BigEndian.Uint16(p.payload[0:2])), int(binary.BigEndian.Uint16(p.payload[2:4])), true
}

// echoRequestType returns the echo request type of the family.
func echoRequestType(v6 bool) icmp.Type {
	if v6 {
		return ipv6.ICMPTypeEchoRequest
	}

	return ipv4.ICMPTypeEcho
}

// isEchoReply reports whether msg is an echo reply.
func isEchoReply(msg *icmp.Message) bool {
	return msg.Type == ipv4.ICMPTypeEchoReply || msg.Type == ipv6.ICMPTypeEchoReply
}

// Names of the destination unreachable codes, by ICMP version.
var (
	unreachable4 = map[int]string{
		0:  "network unreachable",
		1:  "host unreachable",
		2:  "protocol unreachable",
		3:  "port unreachable",
		4:  "fragmentation needed",
		9:  "administratively prohibited",
		10: "administratively prohibited",
		13: "administratively prohibited",
	}
	unreachable6 = map[int]string{
		0: "no route to destination",
		1: "administratively prohibited",
		3: "address unreachable",
		4: "port unreachable",
	}
)

// describeICMP names an ICMP error message the way ping and traceroute print it.
func describeICMP(msg *icmp.Message) string {
	var codes map[int]string

	switch msg.Type {
	case ipv4.ICMPTypeDestinationUnreachable:
		codes = unreachable4
	case ipv6.ICMPTypeDestinationUnreachable:
		codes = unreachable6
	case ipv4.ICMPTypeTimeExceeded, ipv6.ICMPTypeTimeExceeded:
		return "time exceeded"
	case ipv6.ICMPTypePacketTooBig:
		return "packet too big"
	case ipv4.ICMPTypeParameterProblem, ipv6.ICMPTypeParameterProblem:
		return "parameter problem"
	case ipv4.ICMPTypeEchoReply, ipv6.ICMPTypeEchoReply:
		return "echo reply"
	default:
		return fmt.Sprintf("ICMP type %v code %d", msg.Type, msg.Code)
	}

	if name, ok := codes[msg.Code]; ok {
		return name
	}

	return fmt.Sprintf("destination unreachable (code %d)", msg.Code)
}

// isPortUnreachable reports whether msg says that the destination port is closed,
// which is how a UDP probe learns that it reached the target.
func isPortUnreachable(msg *icmp.Message) bool {
	return (msg.Type == ipv4.ICMPTypeDestinationUnreachable && msg.Code == 3) ||
		(msg.Type == ipv6.ICMPTypeDestinationUnreachable && msg.Code == 4)
}

// isDestinationUnreachable reports whether msg is any destination unreachable message.
func isDestinationUnreachable(msg *icmp.Message) bool {
	return msg.Type == ipv4.ICMPTypeDestinationUnreachable || msg.Type == ipv6.ICMPTypeDestinationUnreachable
}

// socketError explains a failure to open or bind a socket.
func socketError(action, iface string, source netip.Addr, err error) error {
	switch {
	case iface != "" && source.IsValid():
		return status.Errorf(codes.InvalidArgument, "%s on interface %q with source %s: %v", action, iface, source, err)
	case iface != "":
		return status.Errorf(codes.InvalidArgument, "%s on interface %q: %v; check the interface name with 'talosctl get links'", action, iface, err)
	case source.IsValid():
		return status.Errorf(codes.InvalidArgument, "%s with source %s: %v; the source must be an address of the node", action, source, err)
	default:
		return status.Errorf(codes.Internal, "%s: %v", action, err)
	}
}
