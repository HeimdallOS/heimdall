// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Command heimdall-qemu exposes the existing MPL QEMU provisioner as a developer tool.
// The imported implementation remains in cmd/talosctl with its original notices.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/spf13/cobra"

	_ "github.com/siderolabs/talos/cmd/talosctl/acompat"
	"github.com/siderolabs/talos/cmd/talosctl/cmd/mgmt"
	"github.com/siderolabs/talos/cmd/talosctl/cmd/mgmt/cluster"
	_ "github.com/siderolabs/talos/cmd/talosctl/cmd/mgmt/cluster/create"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := command().ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func command() *cobra.Command {
	root := &cobra.Command{CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true}, Use: "heimdall-qemu", Short: "Create and manage local QEMU development clusters", SilenceUsage: true, SilenceErrors: true}
	cluster.Cmd.Short = "Manage local QEMU development clusters"
	for _, child := range cluster.Cmd.Commands() {
		switch child.Name() {
		case "create", "destroy", "show":
			child.Hidden = false
			configureQEMU(child)
		default:
			cluster.Cmd.RemoveCommand(child)
		}
	}
	root.AddCommand(cluster.Cmd)
	// The QEMU provider starts its subprocesses through os.Executable.
	for _, child := range mgmt.Commands {
		if child.Hidden && strings.HasSuffix(child.Name(), "-launch") {
			root.AddCommand(child)
		}
	}
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		if flag := cmd.Flags().Lookup("provisioner"); flag != nil && flag.Value.String() != "qemu" {
			return fmt.Errorf("heimdall-qemu only supports --provisioner=qemu")
		}
		for _, name := range []string{"image-cache-path", "image-cache-port", "image-cache-tls-cert-file", "image-cache-tls-key-file"} {
			if cmd.Flags().Changed(name) {
				return fmt.Errorf("heimdall-qemu does not expose image cache serving; use upstream-talosctl cluster create for --%s", name)
			}
		}
		if cluster.PersistentFlags.RemoteEndpoint != "" {
			return fmt.Errorf("heimdall-qemu manages local clusters; omit --remote-endpoint")
		}
		return nil
	}
	return root
}

func configureQEMU(cmd *cobra.Command) {
	if flag := cmd.Flags().Lookup("provisioner"); flag != nil {
		// The existing provisioner flag is a string; setting this default cannot fail.
		if err := flag.Value.Set("qemu"); err != nil {
			cmd.PreRunE = func(*cobra.Command, []string) error { return fmt.Errorf("setting QEMU default: %w", err) }
		}
		flag.DefValue = "qemu"
	}
	for _, child := range cmd.Commands() {
		if child.Name() == "docker" {
			cmd.RemoveCommand(child)
			continue
		}
		configureQEMU(child)
	}
}
