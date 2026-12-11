// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/destructive"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/global"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/client/multiplex"
)

// lookUpWipeTargets reads the block devices of every node and finds the
// devices named on the command line of wipe disk.
//
// It runs before the summary, in a dry run as well, so that a name the node
// does not have is reported before the operator confirms anything.
func lookUpWipeTargets(ctx context.Context, clientFactory *global.ClientFactory, names []string) ([]destructive.WipeTarget, error) {
	respCh := multiplex.UnaryViaFactory(ctx, clientFactory,
		func(ctx context.Context, c *client.Client) ([]destructive.BlockDevice, error) {
			ctx, cancel := context.WithTimeout(ctx, destructive.DevicesTimeout)
			defer cancel()

			return destructive.APIDevicesClient{Client: c}.BlockDevices(ctx)
		})

	var (
		nodes []destructive.NodeDevices
		errs  error
	)

	for resp := range respCh {
		if resp.Err != nil {
			errs = errors.Join(errs, fmt.Errorf("reading the block devices of node %s: %w", resp.Node, resp.Err))

			continue
		}

		nodes = append(nodes, destructive.NodeDevices{Node: resp.Node, Devices: resp.Payload})
	}

	if errs != nil {
		return nil, fmt.Errorf("%w\nnothing was changed", errs)
	}

	// the answers arrive in any order; list the nodes as the operator gave them
	order := clientFactory.Nodes()

	slices.SortFunc(nodes, func(a, b destructive.NodeDevices) int {
		return slices.Index(order, a.Node) - slices.Index(order, b.Node)
	})

	return destructive.ResolveWipeTargets(names, nodes)
}
