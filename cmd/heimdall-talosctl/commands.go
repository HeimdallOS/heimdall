// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

//go:embed translations.json
var translations []byte

type entry struct {
	Path     string            `json:"path"`
	Aliases  []string          `json:"aliases,omitempty"`
	Reject   string            `json:"reject,omitempty"`
	Hidden   bool              `json:"hidden,omitempty"`
	Delegate string            `json:"delegate,omitempty"`
	Flags    map[string]string `json:"flags"`
}

type handler func(*cobra.Command, string, *options, []string) error

func commandTree(handle handler) (*cobra.Command, error) {
	var entries []entry
	if err := json.Unmarshal(translations, &entries); err != nil {
		return nil, fmt.Errorf("reading embedded translation table: %w", err)
	}
	root := &cobra.Command{CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true}, Use: "talosctl", Short: "Translate legacy commands into the HeimdallOS node API", SilenceUsage: true, SilenceErrors: true}
	commands := map[string]*cobra.Command{"": root}
	for _, item := range entries {
		if item.Path == "" || item.Path == "cluster" || strings.HasPrefix(item.Path, "cluster ") {
			continue
		}
		parent, name, found := strings.Cut(item.Path, " ")
		if !found {
			parent, name = "", item.Path
		} else {
			index := strings.LastIndex(item.Path, " ")
			parent, name = item.Path[:index], item.Path[index+1:]
		}
		command, err := makeCommand(item, name, handle)
		if err != nil {
			return nil, err
		}
		ancestor := commands[parent]
		if ancestor == nil {
			return nil, fmt.Errorf("translation table has no parent %q", parent)
		}
		ancestor.AddCommand(command)
		commands[item.Path] = command
	}
	root.AddCommand(&cobra.Command{Use: "cluster", Short: "Delegate create/destroy/show to heimdall-qemu"})
	root.AddCommand(&cobra.Command{Use: "migrate-names", Short: "Delegate to kubectl heimdall migrate-names (requires the migration plugin)"})
	return root, nil
}

func makeCommand(item entry, name string, handle handler) (*cobra.Command, error) {
	opts := &options{tail: -1, graceful: true, preserve: true, tryTimeout: "1m"}
	cmd := &cobra.Command{Use: name, Aliases: item.Aliases, Hidden: item.Hidden}
	cmd.Short = item.Reject
	if cmd.Short == "" {
		cmd.Short = "Translate to kubectl using KUBECONFIG"
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if item.Reject != "" {
			return fmt.Errorf("%s: %s", item.Path, item.Reject)
		}
		var rejection error
		cmd.Flags().Visit(func(flag *pflag.Flag) {
			if reason := item.Flags["--"+flag.Name]; reason != "" {
				rejection = fmt.Errorf("%s --%s: %s", item.Path, flag.Name, reason)
			}
		})
		if rejection != nil {
			return rejection
		}
		if item.Path == "apply-config" && cmd.Flags().Changed("timeout") && opts.mode != "try" {
			return fmt.Errorf("apply-config --timeout requires --mode=try; use spec.tryTimeout with the node API try mode")
		}
		return handle(cmd, item.Path, opts, args)
	}
	for flag, reason := range item.Flags {
		name := strings.TrimPrefix(flag, "--")
		if reason != "" {
			cmd.Flags().String(name, "", reason)
			cmd.Flags().Lookup(name).NoOptDefVal = "true"
			continue
		}
		if err := bindFlag(cmd.Flags(), name, opts); err != nil {
			return nil, err
		}
	}
	if item.Path == "reset" {
		cmd.Flags().StringVar(&opts.confirm, "confirm-node-name", "", "Translate to spec.confirmNodeName")
	}
	return cmd, nil
}

func bindFlag(flags *pflag.FlagSet, name string, opts *options) error {
	switch name {
	case "context":
		flags.StringVar(&opts.context, name, "", "Kubeconfig context")
	case "nodes":
		flags.StringSliceVarP(&opts.nodes, name, "n", nil, "Node hostnames, as shown by kubectl get nodes")
	case "output":
		flags.StringVarP(&opts.output, name, "o", "", "kubectl output format")
	case "follow":
		flags.BoolVarP(&opts.follow, name, "f", false, "Follow service logs")
	case "tail":
		flags.IntVar(&opts.tail, name, -1, "Number of log lines")
	case "mode", "wipe-mode":
		flags.StringVar(&opts.mode, name, "", "Node API action mode")
	case "dry-run":
		flags.BoolVar(&opts.dryRun, name, false, "Ask the server to validate without performing the action")
	case "graceful":
		flags.BoolVar(&opts.graceful, name, true, "Drain the node and leave etcd")
	case "reboot":
		flags.BoolVar(&opts.reboot, name, false, "Reboot after resetting")
	case "force-quorum-loss":
		flags.BoolVar(&opts.quorum, name, false, "Translate to spec.allowQuorumLoss")
	case "system-labels-to-wipe":
		flags.StringSliceVar(&opts.labels, name, nil, "System volumes to wipe")
	case "user-disks-to-wipe":
		flags.StringSliceVar(&opts.disks, name, nil, "User disks to wipe")
	default:
		return bindLifecycleFlag(flags, name, opts)
	}
	return nil
}
