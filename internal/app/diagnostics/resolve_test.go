// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package diagnostics //nolint:testpackage // uses the fake stream of the package tests

import (
	"context"
	"net"
	"net/netip"
	"testing"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// startDNS starts a DNS server on a loopback UDP port and returns its port.
// It answers every query with rcode, and with one A record when rcode is success.
func startDNS(t *testing.T, rcode int, address string) uint16 {
	t.Helper()

	conn, err := (&net.ListenConfig{}).ListenPacket(t.Context(), "udp", "127.0.0.1:0")
	require.NoError(t, err)

	server := &dns.Server{
		PacketConn: conn,
		Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
			resp := new(dns.Msg)
			resp.SetRcode(req, rcode)

			if rcode == dns.RcodeSuccess && req.Question[0].Qtype == dns.TypeA {
				rr, err := dns.NewRR(req.Question[0].Name + " 300 IN A " + address)
				if err == nil {
					resp.Answer = append(resp.Answer, rr)
				}
			}

			w.WriteMsg(resp) //nolint:errcheck
		}),
	}

	started := make(chan struct{})
	server.NotifyStartedFunc = func() { close(started) }

	go server.ActivateAndServe() //nolint:errcheck

	<-started

	t.Cleanup(func() { server.Shutdown() }) //nolint:errcheck

	return uint16(conn.LocalAddr().(*net.UDPAddr).Port) //nolint:forcetypeassert
}

func nameserversOn(ports ...uint16) NameserversFunc {
	return func(context.Context) ([]Nameserver, error) {
		out := make([]Nameserver, 0, len(ports))

		for _, port := range ports {
			out = append(out, Nameserver{Addr: netip.MustParseAddr("127.0.0.1"), Port: port})
		}

		return out, nil
	}
}

func TestResolveStopsAtFirstUsableAnswer(t *testing.T) {
	t.Parallel()

	failing := startDNS(t, dns.RcodeServerFailure, "")
	working := startDNS(t, dns.RcodeSuccess, "192.0.2.53")
	unused := startDNS(t, dns.RcodeSuccess, "192.0.2.99")

	s := NewService(nameserversOn(failing, working, unused))
	stream := newFakeStream[diagnostics.ResolveResponse](t)

	require.NoError(t, s.Resolve(&diagnostics.ResolveRequest{Name: "app.example", Types: []string{"a"}}, stream))

	// The failing server is asked first, the working one answers, the third is not asked.
	require.Len(t, stream.sent, 2)

	assert.Equal(t, "SERVFAIL", stream.sent[0].GetRcode())
	assert.False(t, stream.sent[0].GetAnswered())

	answer := stream.sent[1]
	assert.Equal(t, netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), working).String(), answer.GetServer())
	assert.Equal(t, "NOERROR", answer.GetRcode())
	assert.Equal(t, "A", answer.GetType())
	assert.True(t, answer.GetAnswered())
	require.Len(t, answer.GetRecords(), 1)
	assert.Equal(t, "app.example.", answer.GetRecords()[0].GetName())
	assert.Equal(t, "192.0.2.53", answer.GetRecords()[0].GetValue())
	assert.EqualValues(t, 300, answer.GetRecords()[0].GetTtl())
}

func TestResolveAllServers(t *testing.T) {
	t.Parallel()

	first := startDNS(t, dns.RcodeNameError, "")
	second := startDNS(t, dns.RcodeSuccess, "192.0.2.53")

	s := NewService(nameserversOn(first, second))
	stream := newFakeStream[diagnostics.ResolveResponse](t)

	require.NoError(t, s.Resolve(&diagnostics.ResolveRequest{Name: "app.example", AllServers: true}, stream))

	// Two types (A and AAAA) from two servers each.
	require.Len(t, stream.sent, 4)

	// NXDOMAIN is an answer the node uses, so the first server answers both types.
	for _, i := range []int{0, 2} {
		assert.Equal(t, "NXDOMAIN", stream.sent[i].GetRcode())
		assert.True(t, stream.sent[i].GetAnswered())
	}

	for _, i := range []int{1, 3} {
		assert.Equal(t, "NOERROR", stream.sent[i].GetRcode())
		assert.False(t, stream.sent[i].GetAnswered())
	}
}

func TestResolveExplicitServer(t *testing.T) {
	t.Parallel()

	port := startDNS(t, dns.RcodeSuccess, "192.0.2.53")

	// The configured resolvers are not asked when a server is given.
	s := NewService(func(context.Context) ([]Nameserver, error) {
		t.Error("the node's resolvers were read although a server was given")

		return nil, nil
	})
	stream := newFakeStream[diagnostics.ResolveResponse](t)

	server := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port).String()

	require.NoError(t, s.Resolve(&diagnostics.ResolveRequest{Name: "app.example", Types: []string{"A"}, Server: server}, stream))
	require.Len(t, stream.sent, 1)
	assert.True(t, stream.sent[0].GetAnswered())
}

func TestResolveErrors(t *testing.T) {
	t.Parallel()

	s := NewService(nameserversOn())
	stream := newFakeStream[diagnostics.ResolveResponse](t)

	err := s.Resolve(&diagnostics.ResolveRequest{Name: "app.example"}, stream)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))

	err = s.Resolve(&diagnostics.ResolveRequest{Name: "app.example", Types: []string{"NOPE"}}, stream)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	err = s.Resolve(&diagnostics.ResolveRequest{Name: "app.example", Server: "not a server"}, stream)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	err = s.Resolve(&diagnostics.ResolveRequest{}, stream)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestParseResolveRequestReverse(t *testing.T) {
	t.Parallel()

	p, err := parseResolveRequest(&diagnostics.ResolveRequest{Name: "192.0.2.10"})
	require.NoError(t, err)
	assert.Equal(t, "10.2.0.192.in-addr.arpa.", p.name)
	assert.Equal(t, []uint16{dns.TypePTR}, p.types)
}

func TestResolveDNSOverHTTPSIsReported(t *testing.T) {
	t.Parallel()

	s := NewService(func(context.Context) ([]Nameserver, error) {
		return []Nameserver{{Addr: netip.MustParseAddr("127.0.0.1"), HTTPS: true}}, nil
	})
	stream := newFakeStream[diagnostics.ResolveResponse](t)

	require.NoError(t, s.Resolve(&diagnostics.ResolveRequest{Name: "app.example", Types: []string{"A"}}, stream))
	require.Len(t, stream.sent, 1)
	assert.Contains(t, stream.sent[0].GetError(), "DNS over HTTPS")
	assert.False(t, stream.sent[0].GetAnswered())
}
