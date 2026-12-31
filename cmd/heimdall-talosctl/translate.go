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
	Args         []string
	Body         string
	InputCommand string
	// Note is printed after the kubectl command, when an old flag has no effect on it.
	Note string
	// Wait follows a KubernetesUpgrade after the command created it, for upgrade-k8s.
	Wait *kubernetesUpgradeWait
}

type options struct {
	context  string
	nodes    []string
	output   string
	follow   bool
	tail     int
	mode     string
	dryRun   bool
	confirm  string
	graceful bool
	reboot   bool
	quorum   bool
	labels   []string
	disks    []string
	image    string
	stage    bool
	force    bool
	k8s      kubernetesUpgradeOptions
	// changed holds the names of the flags given on the command line.
	changed map[string]bool
}

// kubectlFunc runs kubectl with args, reading stdin and writing stdout and stderr; tests
// replace it with a fake kubectl.
type kubectlFunc func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	return runWith(ctx, args, stdin, stdout, stderr, runKubectl)
}

func runWith(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, kubectl kubectlFunc) error {
	root, err := commandTree(func(cmd *cobra.Command, path string, opts *options, operands []string) error {
		call, err := translate(path, opts, operands)
		if err != nil {
			return err
		}
		return perform(cmd.Context(), call, kubectl, stdin, stdout, stderr)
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

// perform prints the kubectl command and runs it, and then follows what it started when the old
// command waited for the result.
func perform(ctx context.Context, call invocation, kubectl kubectlFunc, stdin io.Reader, stdout, stderr io.Writer) error {
	if err := announce(stderr, call); err != nil {
		return err
	}
	if call.Wait != nil {
		return call.Wait.run(ctx, call, kubectl, stdout, stderr)
	}
	return execute(ctx, call, kubectl, stdin, stdout, stderr)
}

// announce prints the kubectl command first, then the note about it, if there is one.
func announce(stderr io.Writer, call invocation) error {
	if _, err := fmt.Fprintln(stderr, display(call)); err != nil {
		return fmt.Errorf("printing equivalent command: %w", err)
	}
	if call.Note != "" {
		if _, err := fmt.Fprintln(stderr, "note: "+call.Note); err != nil {
			return fmt.Errorf("printing a note: %w", err)
		}
	}
	return nil
}

func program(invocation) string {
	return "kubectl"
}

func execute(ctx context.Context, call invocation, kubectl kubectlFunc, stdin io.Reader, stdout, stderr io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	if call.Body != "" {
		stdin = strings.NewReader(call.Body)
	}
	if err := kubectl(ctx, call.Args, stdin, stdout, stderr); err != nil {
		return fmt.Errorf("running %s: %w", program(call), err)
	}
	return nil
}

func runKubectl(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, "kubectl", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("kubectl failed: %w", err)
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

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9@%+=:,./_-]+$`)

// shellQuote quotes a word for a POSIX shell only when it needs quoting, so that the printed
// command reads like one a person would type.
func shellQuote(value string) string {
	if shellSafe.MatchString(value) {
		return value
	}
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
	case "upgrade":
		return upgradeRequest(opts, operands)
	case "upgrade-k8s":
		return kubernetesUpgradeRequest(opts, operands)
	default:
		return invocation{}, fmt.Errorf("%s has no node API equivalent yet; use the full talosctl for this operation", path)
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
