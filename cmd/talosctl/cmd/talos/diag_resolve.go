// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

var diagResolveFlags struct {
	types   []string
	server  string
	all     bool
	timeout time.Duration
}

var diagResolveCmd = &cobra.Command{
	Use:   "resolve <name>",
	Short: "Look a name up through the DNS servers of the node",
	Long: `Look a name up through the DNS servers configured on the node and print the answer of every
server asked. The servers are asked in the order the node asks them, and the command stops at
the first answer the node would use, marked "used by the node"; --all asks every server, so
you can compare their answers. --server asks one server instead of the configured ones.

The name is queried as given: search domains are not applied. An IP address is looked up as
a PTR record. The command fails when no server gives an answer.`,
	Example: `  talosctl -n 172.20.0.2 diag resolve example.com
  talosctl -n 172.20.0.2 diag resolve --type MX --all example.com
  talosctl -n 172.20.0.2 diag resolve --server 1.1.1.1 example.com`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runDiag(cmd.Context(), &diagResolveFlags, "diag resolve", func(ctx context.Context, c diagnostics.DiagnosticsClient) error {
			stream, err := c.Resolve(ctx, &diagnostics.ResolveRequest{
				Name:       args[0],
				Types:      diagResolveFlags.types,
				Server:     diagResolveFlags.server,
				AllServers: diagResolveFlags.all,
				Timeout:    optionalDuration(diagResolveFlags.timeout),
			})
			if err != nil {
				return explainDiagError(err)
			}

			return printResolve(safeout.Stdout(), args[0], stream)
		})
	},
}

func printResolve(w io.Writer, name string, stream diagStream[diagnostics.ResolveResponse]) error {
	answered := false

	err := receiveAll(stream, func(resp *diagnostics.ResolveResponse) error {
		answered = answered || resp.GetAnswered()

		fmt.Fprintf(w, "%s %s via %s", name, resp.GetType(), resp.GetServer())

		if resp.GetError() != "" {
			fmt.Fprintf(w, ": no response after %s: %s\n", formatRTT(resp.GetRtt()), resp.GetError())

			return nil
		}

		fmt.Fprintf(w, ": %s in %s", resp.GetRcode(), formatRTT(resp.GetRtt()))

		if resp.GetTcp() {
			fmt.Fprint(w, " over TCP")
		}

		if resp.GetAnswered() {
			fmt.Fprint(w, ", used by the node")
		}

		fmt.Fprintln(w)

		for _, record := range resp.GetRecords() {
			fmt.Fprintf(w, "    %s\t%d\t%s\t%s\n", record.GetName(), record.GetTtl(), record.GetType(), record.GetValue())
		}

		return nil
	})
	if err != nil {
		return err
	}

	if !answered {
		return fmt.Errorf("no DNS server gave an answer for %s", name)
	}

	return nil
}

func init() {
	diagResolveCmd.Flags().StringSliceVarP(&diagResolveFlags.types, "type", "t", nil, "record types to query, such as A, AAAA, MX or TXT (default A and AAAA)")
	diagResolveCmd.Flags().StringVar(&diagResolveFlags.server, "server", "", "ask this DNS server (address or address:port) instead of the node's resolvers")
	diagResolveCmd.Flags().BoolVar(&diagResolveFlags.all, "all", false, "ask every resolver, not only until one answers")
	diagResolveCmd.Flags().DurationVar(&diagResolveFlags.timeout, "timeout", 2*time.Second, "time to wait for each server (at most 10s)")

	diagCmd.AddCommand(diagResolveCmd)
}
