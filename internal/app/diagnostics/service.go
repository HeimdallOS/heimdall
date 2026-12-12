// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package diagnostics implements the heimdall.diagnostics.Diagnostics API:
// ping, traceroute, DNS lookups and HTTP checks run from the node itself.
package diagnostics

import (
	"context"
	"crypto/x509"
	"fmt"
	"net"
	"net/netip"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// Nameserver is a DNS server the node resolves names through.
type Nameserver struct {
	// Addr is the address of the server.
	Addr netip.Addr
	// Port is the port of the server; zero means 53, or 853 for DNS over TLS.
	Port uint16
	// TLSServerName is set when the node talks to the server over DNS over TLS.
	TLSServerName string
	// HTTPS is set when the node talks to the server over DNS over HTTPS.
	HTTPS bool
}

// NameserversFunc returns the DNS servers the node uses, in the order the node asks them.
type NameserversFunc func(ctx context.Context) ([]Nameserver, error)

// Service implements diagnostics.DiagnosticsServer.
type Service struct {
	diagnostics.UnimplementedDiagnosticsServer

	nameservers NameserversFunc
	lookup      func(ctx context.Context, network, host string) ([]netip.Addr, error)
	// roots verify TLS certificates; nil means the root certificates of the system.
	roots *x509.CertPool
}

// NewService creates the diagnostics service.
//
// nameservers returns the DNS servers configured on the node; Resolve asks them.
func NewService(nameservers NameserversFunc) *Service {
	return &Service{
		nameservers: nameservers,
		lookup:      net.DefaultResolver.LookupNetIP,
	}
}

// Limits of the requests. They keep a single request from flooding the network
// or holding a stream open for hours.
const (
	defaultPingCount    = 4
	maxPingCount        = 1000
	defaultPingInterval = time.Second
	minPingInterval     = 200 * time.Millisecond
	maxPingInterval     = time.Minute
	defaultPingSize     = 56
	maxPingSize         = 65000

	defaultProbeTimeout = time.Second
	maxProbeTimeout     = 10 * time.Second

	defaultMaxHops   = 30
	maxMaxHops       = 64
	defaultProbes    = 3
	maxProbes        = 10
	defaultUDPPort   = 33434
	maxUDPPort       = 65535
	defaultDNSWait   = 2 * time.Second
	defaultHTTPWait  = 10 * time.Second
	maxHTTPWait      = time.Minute
	maxHTTPBodyBytes = 1 << 20
)

// durationOr returns the duration d, or def when d is unset or zero, and checks
// that the result lies within [lowest, highest].
func durationOr(field string, d *durationpb.Duration, def, lowest, highest time.Duration) (time.Duration, error) {
	if d == nil || d.AsDuration() == 0 {
		return def, nil
	}

	if err := d.CheckValid(); err != nil {
		return 0, status.Errorf(codes.InvalidArgument, "%s is not a valid duration: %v", field, err)
	}

	v := d.AsDuration()
	if v < lowest || v > highest {
		return 0, status.Errorf(codes.InvalidArgument, "%s is %s; it must be between %s and %s", field, v, lowest, highest)
	}

	return v, nil
}

// uintOr returns v, or def when v is zero, and checks that the result is at most highest.
func uintOr(field string, v, def, highest uint32) (uint32, error) {
	if v == 0 {
		return def, nil
	}

	if v > highest {
		return 0, status.Errorf(codes.InvalidArgument, "%s is %d; the maximum is %d", field, v, highest)
	}

	return v, nil
}

// parseSource parses the optional source address of a request.
func parseSource(source string) (netip.Addr, error) {
	if source == "" {
		return netip.Addr{}, nil
	}

	addr, err := netip.ParseAddr(source)
	if err != nil {
		return netip.Addr{}, status.Errorf(codes.InvalidArgument, "source %q is not an IP address", source)
	}

	return addr.Unmap(), nil
}

// resolveTarget turns the target of a request into one IP address.
//
// A target that is an IP address is used as is. A host name is resolved through
// the node's resolver, and the first address of the requested family is used.
// When the request sets a source address, the family of the source wins.
func (s *Service) resolveTarget(ctx context.Context, target string, family diagnostics.AddressFamily, source netip.Addr) (netip.Addr, error) {
	if target == "" {
		return netip.Addr{}, status.Error(codes.InvalidArgument, "target is empty; give a host name or an IP address")
	}

	family, err := familyOf(family, source)
	if err != nil {
		return netip.Addr{}, err
	}

	if addr, parseErr := netip.ParseAddr(target); parseErr == nil {
		addr = addr.Unmap()

		if !inFamily(addr, family) {
			return netip.Addr{}, status.Errorf(codes.InvalidArgument, "target %s does not belong to the requested address family", addr)
		}

		return addr, nil
	}

	network := "ip"

	switch family {
	case diagnostics.AddressFamily_ADDRESS_FAMILY_IPV4:
		network = "ip4"
	case diagnostics.AddressFamily_ADDRESS_FAMILY_IPV6:
		network = "ip6"
	case diagnostics.AddressFamily_ADDRESS_FAMILY_ANY:
	}

	addrs, err := s.lookup(ctx, network, target)
	if err != nil {
		return netip.Addr{}, status.Errorf(codes.NotFound, "resolving %q on the node: %v", target, err)
	}

	if len(addrs) == 0 {
		return netip.Addr{}, status.Errorf(codes.NotFound, "%q has no %s address", target, network)
	}

	return addrs[0].Unmap(), nil
}

// familyOf returns the address family a request uses: the family of the
// source address when the request sets one, the requested family otherwise.
func familyOf(family diagnostics.AddressFamily, source netip.Addr) (diagnostics.AddressFamily, error) {
	if !source.IsValid() {
		return family, nil
	}

	if family != diagnostics.AddressFamily_ADDRESS_FAMILY_ANY && !inFamily(source, family) {
		return family, status.Errorf(codes.InvalidArgument, "source %s does not belong to the requested address family", source)
	}

	if source.Is4() {
		return diagnostics.AddressFamily_ADDRESS_FAMILY_IPV4, nil
	}

	return diagnostics.AddressFamily_ADDRESS_FAMILY_IPV6, nil
}

// inFamily reports whether addr belongs to family.
func inFamily(addr netip.Addr, family diagnostics.AddressFamily) bool {
	switch family {
	case diagnostics.AddressFamily_ADDRESS_FAMILY_IPV4:
		return addr.Is4()
	case diagnostics.AddressFamily_ADDRESS_FAMILY_IPV6:
		return addr.Is6()
	case diagnostics.AddressFamily_ADDRESS_FAMILY_ANY:
	}

	return true
}

// sendError converts an error from stream.Send into a gRPC status: the client
// went away, so there is nobody left to tell.
func sendError(err error) error {
	if err == nil {
		return nil
	}

	return fmt.Errorf("sending the result to the client: %w", err)
}
