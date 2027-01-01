// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestReadTranslation(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"accepts global node flags before the command", []string{"-n", "worker-1", "get", "disks"}, []string{"get", "disks.node.heimdallos.dev", "-l", "node.heimdallos.dev/name in (worker-1)"}},
		{"lists kubeconfig contexts", []string{"config", "contexts"}, []string{"config", "get-contexts"}},
		{"selects a kubeconfig context", []string{"config", "context", "lab"}, []string{"config", "use-context", "lab"}},
		{"shows the current kubeconfig context", []string{"config", "context"}, []string{"config", "current-context"}},
		{"scopes resources to the node API", []string{"get", "disks"}, []string{"get", "disks.node.heimdallos.dev"}},
		{"selects several nodes", []string{"services", "-n", "cp-1,worker-1"}, []string{"get", "nodeservices.node.heimdallos.dev", "-l", "node.heimdallos.dev/name in (cp-1,worker-1)"}},
		{"qualifies resource IDs", []string{"get", "links", "eth0", "-n", "worker-1"}, []string{"get", "links.node.heimdallos.dev", "worker-1.eth0"}},
		{"uses kubeconfig contexts", []string{"etcd", "members", "--context", "test"}, []string{"--context", "test", "get", "etcdmembers.node.heimdallos.dev"}},
		{"streams service logs", []string{"logs", "etcd", "-n", "cp-1", "--follow", "--tail", "10"}, []string{"get", "--raw", apiPath + "nodeservices/cp-1.etcd/log?follow=true&tailLines=10"}},
		{"accepts inventory aliases", []string{"g", "links"}, []string{"get", "links.node.heimdallos.dev"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			call, err := parse(t, tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(call.Args, tc.want) {
				t.Fatalf("got %q, want %q", call.Args, tc.want)
			}
		})
	}
}

func TestRejectsBeforeExecution(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"unimplemented command", []string{"bootstrap"}, "full talosctl"},
		{"unknown command", []string{"mystery"}, "unknown command"},
		{"unsupported flag", []string{"get", "links", "--watch"}, "no translation"},
		{"legacy credentials", []string{"services", "--talosconfig", "secret"}, "KUBECONFIG"},
		{"no reset confirmation", []string{"reset", "-n", "worker-1"}, "confirm-node-name"},
		{"mismatched reset confirmation", []string{"reset", "-n", "worker-1", "--confirm-node-name", "cp-1"}, "confirm-node-name"},
		{"no broad reset", []string{"reset", "-n", "cp-1,worker-1"}, "one hostname"},
		{"unsupported reset wait", []string{"reset", "-n", "worker-1", "--wait=false"}, "no translation"},
		{"resource injection", []string{"get", "pods,deployments"}, "resource name"},
		{"no implicit node for object ID", []string{"get", "links", "eth0"}, "one hostname"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parse(t, tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestResetDryRunCarriesSafetyFields(t *testing.T) {
	call, err := parse(t, []string{"reset", "-n", "worker-1", "--confirm-node-name", "worker-1", "--dry-run", "--graceful=false", "--force-quorum-loss", "--system-labels-to-wipe", "STATE,EPHEMERAL"})
	if err != nil {
		t.Fatal(err)
	}
	if call.Args[2] != apiPath+"resets?dryRun=All" {
		t.Fatalf("not a server dry run: %v", call.Args)
	}
	var body struct{ Spec map[string]any }
	if err := json.Unmarshal([]byte(call.Body), &body); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{"nodeName": "worker-1", "confirmNodeName": "worker-1", "graceful": false, "allowQuorumLoss": true} {
		if body.Spec[key] != want {
			t.Errorf("spec.%s = %v, want %v", key, body.Spec[key], want)
		}
	}
	if !strings.Contains(display(call), "dryRun=All") || !strings.Contains(display(call), "confirmNodeName") {
		t.Fatal("printed command omits reset safety fields")
	}
}

func parse(t *testing.T, args []string) (invocation, error) {
	t.Helper()
	var call invocation
	root, err := commandTree(func(_ *cobra.Command, path string, opts *options, operands []string) error {
		var err error
		call, err = translate(path, opts, operands)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	root.SetArgs(args)
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	err = root.ExecuteContext(context.Background())
	return call, err
}

func TestDisplayQuotesOnlyWhereNeeded(t *testing.T) {
	call, err := parse(t, []string{"get", "links", "-n", "cp-1,worker-1", "-o", "jsonpath={.metadata.name}"})
	if err != nil {
		t.Fatal(err)
	}
	want := `kubectl get links.node.heimdallos.dev -l 'node.heimdallos.dev/name in (cp-1,worker-1)' -o 'jsonpath={.metadata.name}'`
	if got := display(call); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
