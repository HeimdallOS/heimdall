// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/siderolabs/go-retry/retry"
	"golang.org/x/sync/errgroup"

	"github.com/siderolabs/talos/cmd/talosctl/cmd/common"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/destructive"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/client/multiplex"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/reporter"
)

const rollingRebootDescription = `Control plane nodes reboot one at a time, so that etcd keeps its quorum. Before the
next one, talosctl waits until etcd on the last one works again. The other nodes
reboot together after them. If a node does not come back, the remaining nodes are
left alone. With --wait=false all nodes reboot at once.`

const (
	// etcdReturnTimeout starts when the node reports that it is ready, which includes its etcd service.
	etcdReturnTimeout  = 5 * time.Minute
	etcdReturnInterval = 2 * time.Second
)

// nodeClients is the part of global.ClientFactory that is needed to reboot nodes.
type nodeClients interface {
	multiplex.ClientFactory
	BuildRandomEndpointClient(ctx context.Context) (*client.Client, error)
}

// someNodes limits a command to a part of its nodes.
type someNodes struct {
	nodeClients

	nodes []string
}

// Nodes implements multiplex.ClientFactory.
func (s someNodes) Nodes() []string { return s.nodes }

// rollingReboot describes how a command reboots its nodes.
type rollingReboot struct {
	// prepare runs before the nodes are drained. It may be nil.
	prepare func(ctx context.Context, clients nodeClients) error
	// reboot reboots all nodes of clients at once and waits until they are back.
	reboot func(ctx context.Context, clients nodeClients) error

	drain        bool
	drainTimeout time.Duration
	k8sEndpoint  string
	// timeout is how long a node may take to be Ready in Kubernetes again.
	timeout time.Duration
	rep     *reporter.Reporter
}

func (r rollingReboot) run(ctx context.Context, clients nodeClients) error {
	batches, err := planBatches(ctx, clients)
	if err != nil {
		return err
	}

	return runBatches(ctx, batches,
		func(ctx context.Context, nodes []string) error {
			return r.runBatch(ctx, someNodes{nodeClients: clients, nodes: nodes})
		},
		func(ctx context.Context, node string) error { return waitForEtcd(ctx, clients, node) },
	)
}

func (r rollingReboot) runBatch(ctx context.Context, clients nodeClients) (retErr error) {
	if r.prepare != nil {
		if err := r.prepare(ctx, clients); err != nil {
			return err
		}
	}

	if r.drain {
		drained, err := drainNodes(ctx, clients, r.k8sEndpoint, r.drainTimeout, r.rep)
		if err != nil {
			return fmt.Errorf("draining the nodes before the reboot: %w", err)
		}

		defer func() {
			err := uncordonNodes(ctx, clients, r.k8sEndpoint, drained, r.timeout, r.rep)
			if err != nil && retErr == nil {
				common.SuppressErrors = false // the tracker prints only the errors of the reboot
			}

			retErr = errors.Join(retErr, err)
		}()
	}

	return r.reboot(ctx, clients)
}

// planBatches returns which nodes may reboot together, in the order of the reboots.
func planBatches(ctx context.Context, clients nodeClients) ([][]string, error) {
	nodes := clients.Nodes()
	if len(nodes) == 1 {
		return [][]string{nodes}, nil
	}

	types := make([]machine.Type, len(nodes))

	eg, ctx := errgroup.WithContext(ctx)

	for i, node := range nodes {
		eg.Go(func() error {
			nodeCtx, c, err := clients.BuildClient(ctx, node)
			if err != nil {
				return fmt.Errorf("connecting to node %s: %w", node, err)
			}

			types[i], err = destructive.APIFactsClient{Client: c}.MachineType(nodeCtx)
			if err != nil {
				return fmt.Errorf("asking node %s whether it is a control plane node: %w", node, err)
			}

			return nil
		})
	}

	if err := eg.Wait(); err != nil {
		return nil, fmt.Errorf("planning the order of the nodes: %w", err)
	}

	return batchesOf(nodes, types), nil
}

func batchesOf(nodes []string, types []machine.Type) [][]string {
	var (
		batches [][]string
		others  []string
	)

	for i, node := range nodes {
		if types[i].IsControlPlane() {
			batches = append(batches, []string{node})
		} else {
			others = append(others, node)
		}
	}

	if len(others) > 0 {
		batches = append(batches, others)
	}

	return batches
}

// runBatches stops at the first batch that fails. Every batch but the last is a single control plane node.
func runBatches(
	ctx context.Context,
	batches [][]string,
	reboot func(ctx context.Context, nodes []string) error,
	waitForEtcd func(ctx context.Context, node string) error,
) error {
	for i, batch := range batches {
		common.SuppressErrors = false // the tracker of the last batch has set it

		if err := reboot(ctx, batch); err != nil {
			reportUntouched(batches[i+1:])

			return err
		}

		if i == len(batches)-1 {
			break
		}

		err := ctx.Err() // the reboot does not report that it was interrupted
		if err == nil {
			err = waitForEtcd(ctx, batch[0])
		}

		if err != nil {
			reportUntouched(batches[i+1:])

			common.SuppressErrors = false

			return err
		}
	}

	return nil
}

func reportUntouched(batches [][]string) {
	var nodes []string

	for _, batch := range batches {
		nodes = append(nodes, batch...)
	}

	if len(nodes) > 0 {
		fmt.Fprintf(safeout.Stderr(), "stopped, these nodes were not touched: %s\n", strings.Join(nodes, ", ")) //nolint:errcheck
	}
}

func waitForEtcd(ctx context.Context, clients nodeClients, node string) error {
	nodeCtx, c, err := clients.BuildClient(ctx, node)
	if err != nil {
		return fmt.Errorf("connecting to node %s: %w", node, err)
	}

	if err := retry.Constant(etcdReturnTimeout, retry.WithUnits(etcdReturnInterval)).RetryWithContext(nodeCtx,
		func(ctx context.Context) error {
			resp, err := c.EtcdStatus(ctx)
			if err != nil {
				return retry.ExpectedError(err)
			}

			return retry.ExpectedError(checkEtcdStatus(resp))
		},
	); err != nil {
		return fmt.Errorf("etcd on node %s does not work after the reboot, see \"talosctl -n %s etcd status\": %w", node, node, err)
	}

	return nil
}

// checkEtcdStatus returns why the member does not count towards the quorum yet.
func checkEtcdStatus(resp *machineapi.EtcdStatusResponse) error {
	if len(resp.GetMessages()) == 0 {
		return errors.New("the node returned no etcd status")
	}

	status := resp.GetMessages()[0].GetMemberStatus()

	switch {
	case len(status.GetErrors()) > 0:
		return fmt.Errorf("the member reports %s", strings.Join(status.GetErrors(), ", "))
	case status.GetLeader() == 0:
		return errors.New("the member has no leader")
	case status.GetIsLearner():
		return errors.New("the member is still a learner and has no vote")
	default:
		return nil
	}
}
