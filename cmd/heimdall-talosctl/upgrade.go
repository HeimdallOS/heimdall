// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/pflag"
)

func bindLifecycleFlag(flags *pflag.FlagSet, name string, opts *options) error {
	switch name {
	case "image":
		flags.StringVarP(&opts.image, name, "i", "", "Installer image reference")
	case "stage":
		flags.BoolVarP(&opts.stage, name, "s", false, "Stage the upgrade to perform it after a reboot")
	case "force":
		flags.BoolVarP(&opts.force, name, "f", false, "Translate to spec.allowQuorumLoss")
	case "reboot-mode":
		flags.StringVarP(&opts.mode, name, "m", "", "Upgrade reboot mode")
	default:
		return fmt.Errorf("translation table has no handler for --%s", name)
	}
	return nil
}

func upgradeRequest(opts *options, operands []string) (invocation, error) {
	if len(opts.nodes) != 1 || len(operands) != 0 {
		return invocation{}, fmt.Errorf("upgrade needs one --nodes hostname and no positional arguments")
	}
	if opts.image == "" {
		return invocation{}, fmt.Errorf("upgrade needs --image; use kubectl create with an Upgrade specifying spec.image")
	}
	spec := map[string]any{"nodeName": opts.nodes[0], "image": opts.image}
	if opts.stage {
		spec["stage"] = true
	}
	if opts.force {
		spec["allowQuorumLoss"] = true
	}
	if opts.mode != "" {
		spec["rebootMode"] = opts.mode
	}
	body, err := json.Marshal(map[string]any{"apiVersion": "node.heimdallos.dev/v1alpha1", "kind": "Upgrade", "metadata": map[string]any{}, "spec": spec})
	if err != nil {
		return invocation{}, fmt.Errorf("encoding Upgrade: %w", err)
	}
	return invocation{Args: []string{"create", "--raw", apiPath + "upgrades", "-f", "-"}, Body: string(body)}, nil
}
