// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/destructive"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/global"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
)

var resetConfirmFlags struct {
	destructive.Flags

	forceQuorumLoss bool
}

const resetConfirmHelp = `Before anything is wiped, talosctl reads each target node through its API and
prints what the reset will do: the node name, its role, whether it is an etcd
member, what is wiped and what happens to the node afterwards. It then asks you
to type the node name (or "reset N nodes" for several nodes) to confirm.

When standard input is not a terminal, talosctl does not ask: pass --yes to
reset without confirmation, for example in a script. Pass --dry-run to print
the summary and exit without resetting anything.

talosctl refuses a reset that would leave etcd without quorum, for example
resetting two of three control plane nodes at once, or the only control plane
node of a cluster which has other nodes. An etcd member whose node does not
answer counts as lost: after a reset with --graceful=false the member of the
reset node stays registered, so resetting a second control plane node of three
is refused. Pass --force-quorum-loss to reset anyway.`

// confirmReset shows what the reset will do and asks the operator to confirm it.
//
// It returns true when the reset should go ahead, and the context for the reset requests. The nodes
// count the etcd members once more, and the context tells them when they do not have to.
func confirmReset(ctx context.Context, clientFactory *global.ClientFactory, req *machineapi.ResetRequest) (context.Context, bool, error) {
	nodes := make([]destructive.NodeFacts, 0, len(clientFactory.Nodes()))

	for _, node := range clientFactory.Nodes() {
		nodeCtx, c, err := clientFactory.BuildClient(ctx, node)
		if err != nil {
			nodes = append(nodes, destructive.NodeFacts{
				Node:     safeout.Cell(node),
				Problems: []string{"could not connect: " + safeout.Cell(err.Error())},
			})

			continue
		}

		nodes = append(nodes, destructive.CollectNodeFacts(nodeCtx, node, destructive.APIFactsClient{Client: c}))
	}

	labels := make([]string, 0, len(req.GetSystemPartitionsToWipe()))

	for _, spec := range req.GetSystemPartitionsToWipe() {
		if spec.GetWipe() {
			labels = append(labels, safeout.Cell(spec.GetLabel()))
		}
	}

	plan := destructive.NewResetPlan(destructive.ResetOptions{
		Graceful:           req.GetGraceful(),
		Reboot:             req.GetReboot(),
		Mode:               req.GetMode(),
		SystemLabelsToWipe: labels,
		UserDisksToWipe:    req.GetUserDisksToWipe(),
	}, nodes)

	proceed, err := destructive.Ask(destructive.StdTerminal(), resetConfirmFlags.Flags, plan.Prompt(resetConfirmFlags.forceQuorumLoss))

	if resetConfirmFlags.forceQuorumLoss || plan.Etcd.WholeCluster {
		ctx = client.WithQuorumLossAllowed(ctx)
	}

	return ctx, proceed, err
}

func init() {
	resetConfirmFlags.AddFlags(resetCmd.Flags(), "reset the nodes", "resetting")
	resetCmd.Flags().BoolVar(&resetConfirmFlags.forceQuorumLoss, "force-quorum-loss", false,
		"reset even if etcd is left without quorum, or every etcd member of a cluster with other nodes is reset")
}
