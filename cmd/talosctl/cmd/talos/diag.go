// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
	"github.com/siderolabs/talos/pkg/machinery/client"
)

// diagCmd groups the network checks that run on the node.
var diagCmd = &cobra.Command{
	Use:   "diag",
	Short: "Check the network from a node: ping, traceroute, DNS lookups and HTTP checks",
	Long: `The diag commands run network checks on the node itself, through the node API,
so you do not need to start a debug pod or a privileged container to find out
what the node sees. Every command talks to one node, given with --nodes.

The checks need the os:operator or os:admin role.`,
}

// diagFamilyFlags selects the address family of a check.
type diagFamilyFlags struct {
	ipv4 bool
	ipv6 bool
}

func (f *diagFamilyFlags) register(cmd *cobra.Command) {
	cmd.Flags().BoolVarP(&f.ipv4, "ipv4", "4", false, "use IPv4 when the target is a host name")
	cmd.Flags().BoolVarP(&f.ipv6, "ipv6", "6", false, "use IPv6 when the target is a host name")
	cmd.MarkFlagsMutuallyExclusive("ipv4", "ipv6")
}

func (f *diagFamilyFlags) family() diagnostics.AddressFamily {
	switch {
	case f.ipv4:
		return diagnostics.AddressFamily_ADDRESS_FAMILY_IPV4
	case f.ipv6:
		return diagnostics.AddressFamily_ADDRESS_FAMILY_IPV6
	default:
		return diagnostics.AddressFamily_ADDRESS_FAMILY_ANY
	}
}

// diagStream is the client side of a server-streaming diagnostics call.
type diagStream[T any] interface {
	Recv() (*T, error)
}

// runDiag connects to the single node of the command and runs call with the diagnostics client.
func runDiag(ctx context.Context, flags any, commandName string, call func(ctx context.Context, c diagnostics.DiagnosticsClient) error) error {
	clientFactory, err := NewClientFactory(ctx, flags)
	if err != nil {
		return err
	}

	defer clientFactory.Close() //nolint:errcheck

	ctx, c, _, err := clientFactory.BuildClientEnforceSingleNode(ctx, commandName)
	if err != nil {
		return err
	}

	return call(ctx, c.DiagnosticsService())
}

// receiveAll calls handle for every message of stream until the stream ends.
func receiveAll[T any](stream diagStream[T], handle func(*T) error) error {
	for {
		msg, err := stream.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}

			return explainDiagError(err)
		}

		if handleErr := handle(msg); handleErr != nil {
			return handleErr
		}
	}
}

// explainDiagError adds a hint to the errors of a node that does not serve diagnostics.
func explainDiagError(err error) error {
	if client.StatusCode(err) == codes.Unimplemented {
		return fmt.Errorf("%w; the node does not serve the diagnostics API, which HeimdallOS nodes provide", err)
	}

	return err
}

// optionalDuration converts a flag value to a protobuf duration; zero leaves the server default.
func optionalDuration(d time.Duration) *durationpb.Duration {
	if d == 0 {
		return nil
	}

	return durationpb.New(d)
}

// formatRTT prints a round-trip time in milliseconds, as ping does.
func formatRTT(d *durationpb.Duration) string {
	return fmt.Sprintf("%.3f ms", float64(d.AsDuration())/float64(time.Millisecond))
}

func init() {
	addCommand(diagCmd)
}
