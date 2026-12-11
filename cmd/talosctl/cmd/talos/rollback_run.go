// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/action"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/global"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/helpers"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/nodedrain"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	"github.com/siderolabs/talos/pkg/flags"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/client/multiplex"
	"github.com/siderolabs/talos/pkg/reporter"
)

const rollbackCmdDescriptionLong = `Rollback a node to the previous installation.

The node switches its boot entry back to the installation it ran before the
last upgrade and reboots into it. Like upgrade, rollback first drains the
Kubernetes node, follows the reboot, waits until the node is ready and answers
its API again, and then uncordons it. Pass --drain=false to skip the drain, and
--drain=false --wait=false to return as soon as the node has accepted the rollback.`

var rollbackCmdFlags = struct {
	trackableActionCmdFlags

	progress     flags.PflagExtended[reporter.OutputMode]
	drain        bool
	drainTimeout time.Duration
	k8sEndpoint  string
}{
	progress: reporter.NewOutputModeFlag(),
}

func addRollbackFlags(cmd *cobra.Command) {
	rollbackCmdFlags.addTrackActionFlags(cmd)
	cmd.Flags().Var(rollbackCmdFlags.progress, "progress", fmt.Sprintf("output mode for rollback progress. Values: %v", rollbackCmdFlags.progress.Options()))
	cmd.Flags().BoolVar(&rollbackCmdFlags.drain, "drain", true, "drain the Kubernetes node before rebooting (cordon + evict pods); implies --wait")
	cmd.Flags().DurationVar(&rollbackCmdFlags.drainTimeout, "drain-timeout", nodedrain.DefaultDrainTimeout, "timeout for draining the Kubernetes node")
	helpers.KubernetesEndpointVar(cmd.Flags(), &rollbackCmdFlags.k8sEndpoint, "k8s-endpoint", "", "use endpoint instead of kubeconfig default when draining the Kubernetes node")
}

func rollbackRun(ctx context.Context) (retErr error) {
	if rollbackCmdFlags.debug || rollbackCmdFlags.drain {
		rollbackCmdFlags.wait = true
	}

	clientFactory, err := NewClientFactory(ctx, &rollbackCmdFlags, action.GRPCDialOptions()...)
	if err != nil {
		return err
	}

	defer clientFactory.Close() //nolint:errcheck

	if !rollbackCmdFlags.wait {
		return rollbackNoWait(ctx, clientFactory)
	}

	rep := reporter.New(
		reporter.WithOutputMode(rollbackCmdFlags.progress.Value()),
		reporter.WithLineFilter(safeout.String),
	)

	if rollbackCmdFlags.drain {
		nodeNames, err := drainNodes(ctx, clientFactory, rollbackCmdFlags.k8sEndpoint, rollbackCmdFlags.drainTimeout, rep)
		if err != nil {
			return fmt.Errorf("draining the nodes before the rollback: %w", err)
		}

		defer func() {
			if err := uncordonNodes(ctx, clientFactory, rollbackCmdFlags.k8sEndpoint, nodeNames, rollbackCmdFlags.timeout, rep); err != nil {
				retErr = errors.Join(retErr, err)
			}
		}()
	}

	return action.NewTracker(
		clientFactory,
		action.MachineReadyEventFn,
		rollbackGetActorID,
		action.WithPostCheck(action.RebootedAndReadyPostCheckFn),
		action.WithDebug(rollbackCmdFlags.debug),
		action.WithTimeout(rollbackCmdFlags.timeout),
		action.WithReporter(rep),
	).Run(ctx)
}

// rollbackGetActorID starts the rollback. The Rollback API returns no actor
// ID, so the tracker follows the events that carry none, which are the events
// of the reboot that the rollback starts.
func rollbackGetActorID(ctx context.Context, c *client.Client) (string, error) {
	if err := c.Rollback(ctx); err != nil {
		return "", err
	}

	return "", nil
}

func rollbackNoWait(ctx context.Context, clientFactory *global.ClientFactory) error {
	responseChan := multiplex.UnaryViaFactory(
		ctx, clientFactory,
		func(ctx context.Context, c *client.Client) (struct{}, error) {
			return struct{}{}, c.Rollback(ctx)
		},
	)

	var errs error

	for resp := range responseChan {
		if resp.Err != nil {
			errs = errors.Join(errs, fmt.Errorf("rolling back node %s: %w", resp.Node, resp.Err))

			continue
		}

		fmt.Fprintf(safeout.Stderr(), "%s: rolled back to the previous installation, rebooting\n", resp.Node) //nolint:errcheck
	}

	return errs
}
