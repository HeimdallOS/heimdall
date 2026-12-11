// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package diagnostics

import (
	"context"
	"crypto/tls"
	"net/netip"
	"strings"
	"time"

	"github.com/miekg/dns"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

const (
	dnsPort    = 53
	dnsTLSPort = 853
)

// dnsServer is one server Resolve asks.
type dnsServer struct {
	addr          netip.AddrPort
	tlsServerName string
	https         bool
}

func (s dnsServer) String() string {
	return s.addr.String()
}

// resolveParams are the checked parameters of a resolve request.
type resolveParams struct {
	name    string
	types   []uint16
	timeout time.Duration
}

func parseResolveRequest(req *diagnostics.ResolveRequest) (resolveParams, error) {
	var (
		p   resolveParams
		err error
	)

	if p.timeout, err = durationOr("timeout", req.GetTimeout(), defaultDNSWait, time.Millisecond, maxProbeTimeout); err != nil {
		return p, err
	}

	types := req.GetTypes()
	if len(types) == 0 {
		types = []string{"A", "AAAA"}
	}

	for _, t := range types {
		qtype, ok := dns.StringToType[strings.ToUpper(t)]
		if !ok {
			return p, status.Errorf(codes.InvalidArgument, "%q is not a DNS record type; use a type such as A, AAAA, CNAME, MX, NS, PTR, SRV or TXT", t)
		}

		p.types = append(p.types, qtype)
	}

	name := req.GetName()
	if name == "" {
		return p, status.Error(codes.InvalidArgument, "name is empty")
	}

	// An IP address given for a PTR query is turned into its reverse name.
	if addr, err := netip.ParseAddr(name); err == nil {
		reverse, err := dns.ReverseAddr(addr.String())
		if err != nil {
			return p, status.Errorf(codes.InvalidArgument, "building the reverse name of %s: %v", addr, err)
		}

		if len(req.GetTypes()) == 0 {
			p.types = []uint16{dns.TypePTR}
		}

		name = reverse
	}

	name = dns.Fqdn(name)

	if _, ok := dns.IsDomainName(name); !ok {
		return p, status.Errorf(codes.InvalidArgument, "%q is not a valid domain name", req.GetName())
	}

	p.name = name

	return p, nil
}

// servers returns the servers a resolve request asks: the one it names, or the node's resolvers.
func (s *Service) servers(ctx context.Context, server string) ([]dnsServer, error) {
	if server != "" {
		if addrPort, err := netip.ParseAddrPort(server); err == nil {
			return []dnsServer{{addr: netip.AddrPortFrom(addrPort.Addr().Unmap(), addrPort.Port())}}, nil
		}

		addr, err := netip.ParseAddr(server)
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "server %q is not an IP address or an address:port pair", server)
		}

		return []dnsServer{{addr: netip.AddrPortFrom(addr.Unmap(), dnsPort)}}, nil
	}

	nameservers, err := s.nameservers(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "reading the resolvers of the node: %v", err)
	}

	if len(nameservers) == 0 {
		return nil, status.Error(codes.FailedPrecondition, "the node has no DNS resolvers configured; set machine.network.nameservers or pass a server")
	}

	servers := make([]dnsServer, 0, len(nameservers))

	for _, ns := range nameservers {
		port := ns.Port

		switch {
		case port != 0:
		case ns.TLSServerName != "":
			port = dnsTLSPort
		default:
			port = dnsPort
		}

		servers = append(servers, dnsServer{
			addr:          netip.AddrPortFrom(ns.Addr, port),
			tlsServerName: ns.TLSServerName,
			https:         ns.HTTPS,
		})
	}

	return servers, nil
}

// Resolve implements diagnostics.DiagnosticsServer.
//
// For every record type it asks the servers in the order the node does and
// stops at the first answer the node would use, unless all_servers is set.
func (s *Service) Resolve(req *diagnostics.ResolveRequest, srv diagnostics.Diagnostics_ResolveServer) error {
	ctx := srv.Context()

	p, err := parseResolveRequest(req)
	if err != nil {
		return err
	}

	servers, err := s.servers(ctx, req.GetServer())
	if err != nil {
		return err
	}

	for _, qtype := range p.types {
		if resolveErr := resolveType(ctx, srv, servers, p, qtype, req.GetAllServers()); resolveErr != nil {
			return resolveErr
		}
	}

	return nil
}

// resolveType asks the servers in turn for one record type and sends every
// response to the client. It marks the first usable answer, the one the node
// would use, and stops there unless allServers is set.
func resolveType(
	ctx context.Context,
	srv diagnostics.Diagnostics_ResolveServer,
	servers []dnsServer,
	p resolveParams,
	qtype uint16,
	allServers bool,
) error {
	answered := false

	for _, server := range servers {
		if answered && !allServers {
			return nil
		}

		if err := ctx.Err(); err != nil {
			return status.FromContextError(err).Err()
		}

		resp := queryServer(ctx, server, p.name, qtype, p.timeout)

		if !answered && usableAnswer(resp.GetRcode()) {
			resp.Answered = true
			answered = true
		}

		if err := srv.Send(resp); err != nil {
			return sendError(err)
		}
	}

	return nil
}

// usableAnswer reports whether a resolver stops at a response with this code.
// SERVFAIL and REFUSED make it try the next server.
func usableAnswer(rcode string) bool {
	return rcode != "" && rcode != dns.RcodeToString[dns.RcodeServerFailure] && rcode != dns.RcodeToString[dns.RcodeRefused]
}

// queryServer sends one query to one server. A truncated UDP response is repeated over TCP.
func queryServer(ctx context.Context, server dnsServer, name string, qtype uint16, timeout time.Duration) *diagnostics.ResolveResponse {
	resp := &diagnostics.ResolveResponse{
		Server: server.String(),
		Type:   dns.TypeToString[qtype],
	}

	if server.https {
		resp.Error = "the node reaches this server over DNS over HTTPS, which this check does not support"

		return resp
	}

	msg := new(dns.Msg)
	msg.SetQuestion(name, qtype)

	client := &dns.Client{Net: "udp", Timeout: timeout}

	if server.tlsServerName != "" {
		client.Net = "tcp-tls"
		client.TLSConfig = &tls.Config{ServerName: server.tlsServerName, MinVersion: tls.VersionTLS12}
	}

	answer, rtt, err := client.ExchangeContext(ctx, msg, server.addr.String())
	if err == nil && answer.Truncated && client.Net == "udp" {
		client.Net = "tcp"
		resp.Tcp = true

		answer, rtt, err = client.ExchangeContext(ctx, msg, server.addr.String())
	}

	resp.Rtt = durationpb.New(rtt)

	if err != nil {
		resp.Error = err.Error()

		return resp
	}

	resp.Rcode = dns.RcodeToString[answer.Rcode]

	for _, rr := range answer.Answer {
		header := rr.Header()

		resp.Records = append(resp.Records, &diagnostics.ResolveRecord{
			Name:  header.Name,
			Type:  dns.TypeToString[header.Rrtype],
			Ttl:   header.Ttl,
			Value: strings.TrimPrefix(rr.String(), header.String()),
		})
	}

	return resp
}
