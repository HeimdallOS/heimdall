// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

var diagTracerouteFlags struct {
	diagFamilyFlags

	icmp    bool
	maxHops uint32
	probes  uint32
	timeout time.Duration
	port    uint32
	iface   string
	source  string
}

var diagTracerouteCmd = &cobra.Command{
	Use:   "traceroute <host>",
	Short: "Trace the route from the node to a host",
	Long: `Send probes with a growing TTL from the node and print the router that answers at every hop,
as traceroute does. The probes are UDP datagrams to high ports by default; --icmp sends ICMP
echo requests, which pass firewalls that drop UDP. A hop where no router answers prints "*".`,
	Example: `  talosctl -n 172.20.0.2 diag traceroute 1.1.1.1
  talosctl -n 172.20.0.2 diag traceroute --icmp --max-hops 15 example.com`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runDiag(cmd.Context(), &diagTracerouteFlags, "diag traceroute", func(ctx context.Context, c diagnostics.DiagnosticsClient) error {
			protocol := diagnostics.TracerouteProtocol_TRACEROUTE_PROTOCOL_UDP
			if diagTracerouteFlags.icmp {
				protocol = diagnostics.TracerouteProtocol_TRACEROUTE_PROTOCOL_ICMP
			}

			stream, err := c.Traceroute(ctx, &diagnostics.TracerouteRequest{
				Target:    args[0],
				Protocol:  protocol,
				MaxHops:   diagTracerouteFlags.maxHops,
				Probes:    diagTracerouteFlags.probes,
				Timeout:   optionalDuration(diagTracerouteFlags.timeout),
				Port:      diagTracerouteFlags.port,
				Interface: diagTracerouteFlags.iface,
				Source:    diagTracerouteFlags.source,
				Family:    diagTracerouteFlags.family(),
			})
			if err != nil {
				return explainDiagError(err)
			}

			return printTraceroute(safeout.Stdout(), stream)
		})
	},
}

func printTraceroute(w io.Writer, stream diagStream[diagnostics.TracerouteResponse]) error {
	return receiveAll(stream, func(resp *diagnostics.TracerouteResponse) error {
		switch ev := resp.GetEvent().(type) {
		case *diagnostics.TracerouteResponse_Start:
			protocol := "UDP"
			if ev.Start.GetProtocol() == diagnostics.TracerouteProtocol_TRACEROUTE_PROTOCOL_ICMP {
				protocol = "ICMP"
			}

			fmt.Fprintf(w, "traceroute to %s (%s), %d hops max, %s probes\n",
				ev.Start.GetTarget(), ev.Start.GetAddress(), ev.Start.GetMaxHops(), protocol)
		case *diagnostics.TracerouteResponse_Hop:
			fmt.Fprintln(w, formatHop(ev.Hop))
		}

		return nil
	})
}

// formatHop prints a hop the way traceroute does: the address of the router
// before the first probe it answered, then the round-trip time of every probe.
// An ICMP answer other than time exceeded is appended in brackets.
func formatHop(hop *diagnostics.TracerouteHop) string {
	var (
		b    strings.Builder
		last string
	)

	fmt.Fprintf(&b, "%2d ", hop.GetTtl())

	for _, probe := range hop.GetProbes() {
		if probe.GetTimeout() {
			b.WriteString(" *")

			continue
		}

		if probe.GetFrom() == "" {
			fmt.Fprintf(&b, "  [%s]", probe.GetIcmp())

			continue
		}

		if probe.GetFrom() != last {
			fmt.Fprintf(&b, "  %s", probe.GetFrom())
			last = probe.GetFrom()
		}

		fmt.Fprintf(&b, "  %s", formatRTT(probe.GetRtt()))

		switch probe.GetIcmp() {
		case "time exceeded", "echo reply", "port unreachable":
		default:
			fmt.Fprintf(&b, " [%s]", probe.GetIcmp())
		}
	}

	return b.String()
}

func init() {
	diagTracerouteCmd.Flags().BoolVar(&diagTracerouteFlags.icmp, "icmp", false, "send ICMP echo requests instead of UDP datagrams")
	diagTracerouteCmd.Flags().Uint32VarP(&diagTracerouteFlags.maxHops, "max-hops", "m", 30, "largest TTL to try (at most 64)")
	diagTracerouteCmd.Flags().Uint32VarP(&diagTracerouteFlags.probes, "queries", "q", 3, "probes for every hop (at most 10)")
	diagTracerouteCmd.Flags().DurationVarP(&diagTracerouteFlags.timeout, "timeout", "w", time.Second, "time to wait for the answer to a probe (at most 10s)")
	diagTracerouteCmd.Flags().Uint32VarP(&diagTracerouteFlags.port, "port", "p", 33434, "first destination port of the UDP probes")
	diagTracerouteCmd.Flags().StringVarP(&diagTracerouteFlags.iface, "interface", "i", "", "send from this network interface of the node")
	diagTracerouteCmd.Flags().StringVar(&diagTracerouteFlags.source, "source", "", "send from this address of the node")
	diagTracerouteFlags.register(diagTracerouteCmd)

	diagCmd.AddCommand(diagTracerouteCmd)
}
