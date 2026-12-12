// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package diagnostics

import (
	"context"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"

	"github.com/siderolabs/talos/pkg/machinery/nethelpers"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
)

// NodeNameservers returns the DNS servers of the node, as the network
// controllers last resolved them into the ResolverStatus resource.
func NodeNameservers(st state.State) NameserversFunc {
	return func(ctx context.Context) ([]Nameserver, error) {
		resolvers, err := safe.StateGetByID[*network.ResolverStatus](ctx, st, network.ResolverID)
		if err != nil {
			if state.IsNotFoundError(err) {
				return nil, nil
			}

			return nil, err
		}

		spec := resolvers.TypedSpec()

		if len(spec.NameServers) == 0 {
			out := make([]Nameserver, 0, len(spec.DNSServers)) //nolint:staticcheck // older nodes fill only DNSServers

			for _, addr := range spec.DNSServers { //nolint:staticcheck
				out = append(out, Nameserver{Addr: addr})
			}

			return out, nil
		}

		out := make([]Nameserver, 0, len(spec.NameServers))

		for _, ns := range spec.NameServers {
			server := Nameserver{Addr: ns.Addr}

			switch ns.Protocol {
			case nethelpers.DNSProtocolDNSOverTLS:
				server.TLSServerName = ns.TLSServerName
			case nethelpers.DNSProtocolDNSOverHTTP:
				server.HTTPS = true
			case nethelpers.DNSProtocolDefault:
			}

			out = append(out, server)
		}

		return out, nil
	}
}
