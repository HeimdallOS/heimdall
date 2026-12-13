// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const apiPath = "/apis/node.heimdallos.dev/v1alpha1/"

var nodeNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

type invocation struct {
	Program      string
	Args         []string
	Body         string
	InputCommand string
}

type options struct {
	context    string
	nodes      []string
	output     string
	follow     bool
	tail       int
	mode       string
	dryRun     bool
	confirm    string
	graceful   bool
	reboot     bool
	quorum     bool
	labels     []string
	disks      []string
	file       string
	image      string
	preserve   bool
	stage      bool
	force      bool
	tryTimeout string
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if call, ok, err := delegation(args); ok {
		if err != nil {
			return err
		}
		return printAndExecute(ctx, call, stdin, stdout, stderr)
	}
	root, err := commandTree(func(cmd *cobra.Command, path string, opts *options, operands []string) error {
		call, err := translate(path, opts, operands)
		if err != nil {
			return err
		}
		return printAndExecute(cmd.Context(), call, stdin, stdout, stderr)
	})
	if err != nil {
		return err
	}
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		return fmt.Errorf("talosctl alias: %w", err)
	}
	return nil
}

func printAndExecute(ctx context.Context, call invocation, stdin io.Reader, stdout, stderr io.Writer) error {
	if _, err := fmt.Fprintln(stderr, display(call)); err != nil {
		return fmt.Errorf("printing equivalent command: %w", err)
	}
	return execute(ctx, call, stdin, stdout, stderr)
}

func program(call invocation) string {
	if call.Program != "" {
		return call.Program
	}
	return "kubectl"
}

func execute(ctx context.Context, call invocation, stdin io.Reader, stdout, stderr io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, program(call), call.Args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	if call.Body != "" {
		cmd.Stdin = strings.NewReader(call.Body)
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("running %s: %w", program(call), err)
	}
	return nil
}

func display(call invocation) string {
	words := []string{program(call)}
	for _, arg := range call.Args {
		words = append(words, shellQuote(arg))
	}
	command := strings.Join(words, " ")
	if call.InputCommand != "" {
		command = call.InputCommand + " | " + command
	} else if call.Body != "" {
		command = "printf '%s' " + shellQuote(call.Body) + " | " + command
	}
	return command
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func translate(path string, opts *options, operands []string) (invocation, error) {
	for _, node := range opts.nodes {
		if len(node) > 253 || !nodeNamePattern.MatchString(node) || net.ParseIP(node) != nil {
			return invocation{}, fmt.Errorf("node %q must be a hostname from kubectl get nodes; IP address selection is not implemented", node)
		}
	}
	call, err := translateRequest(path, opts, operands)
	if err != nil {
		return invocation{}, err
	}
	if opts.context != "" {
		call.Args = append([]string{"--context", opts.context}, call.Args...)
	}
	return call, nil
}

func translateRequest(path string, opts *options, operands []string) (invocation, error) {
	switch path {
	case "config contexts", "config context":
		return contextRequest(path, operands)
	case "get":
		if len(operands) < 1 || len(operands) > 2 {
			return invocation{}, fmt.Errorf("get needs RESOURCE and optional ID; use kubectl api-resources --api-group=node.heimdallos.dev")
		}
		return readRequest(operands[0], operands[1:], opts)
	case "service":
		return readRequest("nodeservices", operands, opts)
	case "etcd members":
		return readRequest("etcdmembers", operands, opts)
	case "logs":
		return logRequest(opts, operands)
	case "reboot", "reset":
		return actionRequest(path, opts, operands)
	case "upgrade", "apply-config":
		return lifecycleRequest(path, opts, operands)
	default:
		return invocation{}, fmt.Errorf("%s has no translation; use the upstream talosctl for this operation", path)
	}
}

func contextRequest(path string, operands []string) (invocation, error) {
	if path == "config contexts" && len(operands) == 0 {
		return invocation{Args: []string{"config", "get-contexts"}}, nil
	}
	if path == "config context" {
		if len(operands) == 0 {
			return invocation{Args: []string{"config", "current-context"}}, nil
		}
		if len(operands) == 1 && !strings.HasPrefix(operands[0], "-") {
			return invocation{Args: []string{"config", "use-context", operands[0]}}, nil
		}
	}
	return invocation{}, fmt.Errorf("%s accepts %s; use kubectl config get-contexts or kubectl config use-context NAME", path, "no arguments for listing, one name for selecting")
}

func readRequest(resource string, operands []string, opts *options) (invocation, error) {
	if strings.ContainsAny(resource, "/,. ") || strings.HasPrefix(resource, "-") || resource == "" {
		return invocation{}, fmt.Errorf("resource %q is not a node API resource name; use kubectl api-resources --api-group=node.heimdallos.dev", resource)
	}
	args := []string{"get", resource + ".node.heimdallos.dev"}
	if len(operands) > 1 {
		return invocation{}, fmt.Errorf("use kubectl get for multiple resource names")
	}
	if len(operands) == 1 {
		if len(opts.nodes) != 1 {
			return invocation{}, fmt.Errorf("reading an ID requires --nodes with one hostname; use kubectl get nodes to find it")
		}
		args = append(args, opts.nodes[0]+"."+operands[0])
	} else if len(opts.nodes) > 0 {
		args = append(args, "-l", "node.heimdallos.dev/name in ("+strings.Join(opts.nodes, ",")+")")
	}
	if opts.output != "" {
		args = append(args, "-o", opts.output)
	}
	return invocation{Args: args}, nil
}

func logRequest(opts *options, operands []string) (invocation, error) {
	if len(opts.nodes) != 1 || len(operands) != 1 {
		return invocation{}, fmt.Errorf("logs needs one service and --nodes with one hostname; use kubectl get nodeservices.node.heimdallos.dev to find them")
	}
	query := url.Values{}
	if opts.follow {
		query.Set("follow", "true")
	}
	if opts.tail < -1 {
		return invocation{}, fmt.Errorf("tail must be -1 or a non-negative number of lines")
	}
	if opts.tail >= 0 {
		query.Set("tailLines", fmt.Sprint(opts.tail))
	}
	path := apiPath + "nodeservices/" + url.PathEscape(opts.nodes[0]+"."+operands[0]) + "/log"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return invocation{Args: []string{"get", "--raw", path}}, nil
}

func actionRequest(path string, opts *options, operands []string) (invocation, error) {
	if len(operands) != 0 || len(opts.nodes) != 1 {
		return invocation{}, fmt.Errorf("%s requires --nodes with one hostname and no operands; use kubectl get nodes to find the target", path)
	}
	spec := map[string]any{"nodeName": opts.nodes[0]}
	kind := "Reboot"
	if path == "reset" {
		if opts.confirm != opts.nodes[0] {
			return invocation{}, fmt.Errorf("reset needs --confirm-node-name=%s; use kubectl create with spec.confirmNodeName for an explicit confirmation", opts.nodes[0])
		}
		kind = "Reset"
		spec["confirmNodeName"], spec["allowQuorumLoss"] = opts.confirm, opts.quorum
		spec["graceful"], spec["reboot"] = opts.graceful, opts.reboot
		if len(opts.labels) > 0 {
			spec["systemLabelsToWipe"] = opts.labels
		}
		if len(opts.disks) > 0 {
			spec["userDisksToWipe"] = opts.disks
		}
	}
	if opts.mode != "" {
		spec["mode"] = opts.mode
	}
	body, err := json.Marshal(map[string]any{"apiVersion": "node.heimdallos.dev/v1alpha1", "kind": kind, "metadata": map[string]any{}, "spec": spec})
	if err != nil {
		return invocation{}, fmt.Errorf("encoding %s: %w", kind, err)
	}
	endpoint := apiPath + path + "s"
	if opts.dryRun {
		endpoint += "?dryRun=All"
	}
	return invocation{Args: []string{"create", "--raw", endpoint, "-f", "-"}, Body: string(body)}, nil
}
