// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

var diagPingFlags struct {
	diagFamilyFlags

	count     uint32
	interval  time.Duration
	timeout   time.Duration
	size      uint32
	iface     string
	source    string
	ttl       uint32
}

var diagPingCmd = &cobra.Command{
	Use:   "ping <host>",
	Short: "Send ICMP echo requests from the node",
	Long: `Send ICMP echo requests from the node to a host and print every reply, as ping does.
The host is resolved on the node. The command fails when no reply arrives.`,
	Example: `  talosctl -n 172.20.0.2 diag ping 172.20.0.1
  talosctl -n 172.20.0.2 diag ping --count 10 --interval 200ms --interface eth0 example.com`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runDiag(cmd.Context(), &diagPingFlags, "diag ping", func(ctx context.Context, c diagnostics.DiagnosticsClient) error {
			stream, err := c.Ping(ctx, &diagnostics.PingRequest{
				Target:    args[0],
				Count:     diagPingFlags.count,
				Interval:  optionalDuration(diagPingFlags.interval),
				Timeout:   optionalDuration(diagPingFlags.timeout),
				Size:      diagPingFlags.size,
				Interface: diagPingFlags.iface,
				Source:    diagPingFlags.source,
				Family:    diagPingFlags.family(),
				Ttl:       diagPingFlags.ttl,
			})
			if err != nil {
				return explainDiagError(err)
			}

			return printPing(safeout.Stdout(), stream)
		})
	},
}

func printPing(w io.Writer, stream diagStream[diagnostics.PingResponse]) error {
	var (
		address string
		summary *diagnostics.PingSummary
	)

	err := receiveAll(stream, func(resp *diagnostics.PingResponse) error {
		switch ev := resp.GetEvent().(type) {
		case *diagnostics.PingResponse_Start:
			address = ev.Start.GetAddress()

			fmt.Fprintf(w, "PING %s (%s) %d bytes of data.\n", ev.Start.GetTarget(), address, ev.Start.GetSize())
		case *diagnostics.PingResponse_Reply:
			printPingReply(w, ev.Reply)
		case *diagnostics.PingResponse_Summary:
			summary = ev.Summary
		}

		return nil
	})
	if err != nil {
		return err
	}

	if summary == nil {
		return fmt.Errorf("the node ended the ping to %s without a summary", address)
	}

	loss := 0.0
	if summary.GetSent() > 0 {
		loss = 100 * float64(summary.GetSent()-summary.GetReceived()) / float64(summary.GetSent())
	}

	fmt.Fprintf(w, "\n--- %s ping statistics ---\n", address)
	fmt.Fprintf(w, "%d packets transmitted, %d received, %.0f%% packet loss\n", summary.GetSent(), summary.GetReceived(), loss)

	if summary.GetReceived() == 0 {
		return fmt.Errorf("no reply from %s", address)
	}

	fmt.Fprintf(w, "rtt min/avg/max/mdev = %s/%s/%s/%s\n",
		trimMS(summary.GetRttMin()), trimMS(summary.GetRttAvg()), trimMS(summary.GetRttMax()), formatRTT(summary.GetRttStddev()))

	return nil
}

func printPingReply(w io.Writer, reply *diagnostics.PingReply) {
	switch {
	case reply.GetTimeout():
		fmt.Fprintf(w, "no reply for icmp_seq=%d\n", reply.GetSequence())
	case reply.GetError() != "" && reply.GetFrom() != "":
		fmt.Fprintf(w, "From %s icmp_seq=%d %s\n", reply.GetFrom(), reply.GetSequence(), reply.GetError())
	case reply.GetError() != "":
		fmt.Fprintf(w, "icmp_seq=%d %s\n", reply.GetSequence(), reply.GetError())
	default:
		fmt.Fprintf(w, "%d bytes from %s: icmp_seq=%d ttl=%d time=%s\n",
			reply.GetBytes(), reply.GetFrom(), reply.GetSequence(), reply.GetTtl(), formatRTT(reply.GetRtt()))
	}
}

// trimMS prints a duration in milliseconds without the unit, for the statistics line.
func trimMS(d *durationpb.Duration) string {
	return fmt.Sprintf("%.3f", float64(d.AsDuration())/float64(time.Millisecond))
}

func init() {
	diagPingCmd.Flags().Uint32Var(&diagPingFlags.count, "count", 4, "number of echo requests to send (at most 1000)")
	diagPingCmd.Flags().DurationVarP(&diagPingFlags.interval, "interval", "i", time.Second, "time between echo requests (at least 200ms)")
	diagPingCmd.Flags().DurationVarP(&diagPingFlags.timeout, "timeout", "W", time.Second, "time to wait for each reply (at most 10s)")
	diagPingCmd.Flags().Uint32VarP(&diagPingFlags.size, "size", "s", 56, "payload size in bytes")
	diagPingCmd.Flags().StringVarP(&diagPingFlags.iface, "interface", "I", "", "send from this network interface of the node")
	diagPingCmd.Flags().StringVar(&diagPingFlags.source, "source", "", "send from this address of the node")
	diagPingCmd.Flags().Uint32Var(&diagPingFlags.ttl, "ttl", 0, "TTL or hop limit of the echo requests (0 keeps the default)")
	diagPingFlags.register(diagPingCmd)

	diagCmd.AddCommand(diagPingCmd)
}
