// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"github.com/spf13/cobra"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/destructive"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/global"
)

var wipeConfirmFlags destructive.Flags

const wipeConfirmHelp = `Before wiping, talosctl prints what will be wiped on which nodes and asks you to
type the name of the target (or "wipe N <kind>" for several) to confirm. When
standard input is not a terminal, pass --yes to wipe without confirmation.
Pass --dry-run to print the summary and exit without wiping anything.`

// confirmWipe shows what the wipe command will destroy and asks the operator to confirm it.
//
// It returns true when the wipe should go ahead.
func confirmWipe(clientFactory *global.ClientFactory, plan destructive.WipePlan) (bool, error) {
	plan.Nodes = clientFactory.Nodes()

	return destructive.Ask(destructive.StdTerminal(), wipeConfirmFlags, plan.Prompt())
}

func init() {
	wipeConfirmFlags.AddFlags(wipeCmd.PersistentFlags(), "wipe", "wiping")

	for _, cmd := range []*cobra.Command{wipeDiskCmd, wipeLVCmd, wipeVGCmd, wipePVCmd, wipeMDCmd} {
		cmd.Long += "\n\n" + wipeConfirmHelp
	}
}
