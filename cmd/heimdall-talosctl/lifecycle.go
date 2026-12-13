// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/pflag"
)

func delegation(args []string) (invocation, bool, error) {
	if len(args) == 0 {
		return invocation{}, false, nil
	}
	if args[0] == "migrate-names" {
		return invocation{Args: append([]string{"heimdall", "migrate-names"}, args[1:]...)}, true, nil
	}
	if args[0] != "cluster" {
		return invocation{}, false, nil
	}
	if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
		switch args[1] {
		case "create", "destroy", "show":
		default:
			return invocation{}, true, fmt.Errorf("cluster %s is not delegated; use heimdall-qemu cluster create, destroy or show", args[1])
		}
	}
	return invocation{Program: "heimdall-qemu", Args: args}, true, nil
}

func bindLifecycleFlag(flags *pflag.FlagSet, name string, opts *options) error {
	switch name {
	case "file":
		flags.StringVarP(&opts.file, name, "f", "", "Machine configuration file")
	case "image":
		flags.StringVarP(&opts.image, name, "i", "", "Installer image reference")
	case "preserve":
		flags.BoolVar(&opts.preserve, name, true, "Preserve data during upgrade")
	case "stage":
		flags.BoolVar(&opts.stage, name, false, "Stage the upgrade")
	case "force":
		flags.BoolVar(&opts.force, name, false, "Force the upgrade")
	case "reboot-mode":
		flags.StringVarP(&opts.mode, name, "m", "", "Upgrade reboot mode")
	case "timeout":
		flags.StringVar(&opts.tryTimeout, name, "1m", "Rollback timeout for try mode")
	default:
		return fmt.Errorf("translation table has no handler for --%s", name)
	}
	return nil
}

func lifecycleRequest(path string, opts *options, operands []string) (invocation, error) {
	if len(opts.nodes) != 1 || len(operands) != 0 {
		return invocation{}, fmt.Errorf("%s needs one --nodes hostname and no positional arguments", path)
	}
	spec := map[string]any{"nodeName": opts.nodes[0]}
	kind, resource := "Upgrade", "upgrades"
	if path == "upgrade" {
		if opts.image == "" {
			return invocation{}, fmt.Errorf("upgrade needs --image; use kubectl create with an Upgrade specifying spec.image")
		}
		spec["image"], spec["preserve"], spec["stage"], spec["force"] = opts.image, opts.preserve, opts.stage, opts.force
		spec["rebootMode"] = opts.mode
	} else {
		kind, resource = "MachineConfig", "machineconfigs"
		if opts.file == "" || opts.file == "-" {
			return invocation{}, fmt.Errorf("apply-config needs --file PATH; use kubectl create --raw with a MachineConfig for stdin input")
		}
		spec["mode"] = opts.mode
		if opts.mode == "try" {
			spec["tryTimeout"] = opts.tryTimeout
		}
	}
	document := map[string]any{"apiVersion": "node.heimdallos.dev/v1alpha1", "kind": kind, "metadata": map[string]any{}, "spec": spec}
	call := invocation{Args: []string{"create", "--raw", apiPath + resource, "-f", "-"}}
	if opts.dryRun {
		call.Args[2] += "?dryRun=All"
	}
	if path == "apply-config" {
		if err := loadConfiguration(&call, document, spec, opts.file); err != nil {
			return invocation{}, err
		}
	}
	body, err := json.Marshal(document)
	if err != nil {
		return invocation{}, fmt.Errorf("encoding %s: %w", kind, err)
	}
	call.Body = string(body)
	return call, nil
}

func loadConfiguration(call *invocation, document, spec map[string]any, filename string) error {
	// Print a reproducible command referencing the file, never its secret content.
	template, err := json.Marshal(document)
	if err != nil {
		return fmt.Errorf("encoding configuration envelope: %w", err)
	}
	content, err := os.ReadFile(filename)
	if err != nil {
		return fmt.Errorf("reading machine configuration %q: %w", filename, err)
	}
	spec["config"] = string(content)
	const script = `import json,sys; d=json.loads(sys.argv[1]); d["spec"]["config"]=open(sys.argv[2]).read(); print(json.dumps(d))`
	call.InputCommand = "python3 -c " + shellQuote(script) + " " + shellQuote(string(template)) + " " + shellQuote(filename)
	return nil
}
