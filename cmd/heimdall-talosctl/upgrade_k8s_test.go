// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func kubernetesUpgradeSpec(t *testing.T, call invocation) map[string]any {
	t.Helper()
	var body struct {
		APIVersion string         `json:"apiVersion"`
		Kind       string         `json:"kind"`
		Metadata   map[string]any `json:"metadata"`
		Spec       map[string]any `json:"spec"`
	}
	if err := json.Unmarshal([]byte(call.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.APIVersion != "node.heimdallos.dev/v1alpha1" || body.Kind != "KubernetesUpgrade" {
		t.Fatalf("got %s %s, want a node.heimdallos.dev/v1alpha1 KubernetesUpgrade", body.APIVersion, body.Kind)
	}
	if body.Metadata["generateName"] != "kubernetes-upgrade-" {
		t.Fatalf("got metadata %v, want generateName kubernetes-upgrade-", body.Metadata)
	}
	return body.Spec
}

func TestKubernetesUpgradeTranslation(t *testing.T) {
	call, err := parse(t, []string{"upgrade-k8s", "--to", "1.38.1"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"create", "--raw", apiPath + "kubernetesupgrades", "-f", "-"}; !reflect.DeepEqual(call.Args, want) {
		t.Fatalf("got %q, want %q", call.Args, want)
	}
	// the node API refuses unknown fields and keeps its own defaults, so only set flags are sent
	if spec, want := kubernetesUpgradeSpec(t, call), map[string]any{"toVersion": "1.38.1"}; !reflect.DeepEqual(spec, want) {
		t.Fatalf("got %v, want %v", spec, want)
	}
	if call.Note != "" {
		t.Fatalf("got note %q without --nodes", call.Note)
	}
}

func TestKubernetesUpgradeTranslatesEveryOption(t *testing.T) {
	call, err := parse(t, []string{
		"upgrade-k8s", "--context", "lab", "--from", "1.37.4", "--to", "1.38.1", "--dry-run",
		"--pre-pull-images=false", "--upgrade-kubelet=false",
		"--kubelet-image", "mirror.example.com/kubelet",
		"--apiserver-image", "mirror.example.com/kube-apiserver",
		"--controller-manager-image", "mirror.example.com/kube-controller-manager",
		"--scheduler-image", "mirror.example.com/kube-scheduler",
		"--proxy-image", "mirror.example.com/kube-proxy",
		"--manifests-force", "--manifests-no-prune",
		"--manifests-inventory-policy", "AdoptAll",
		"--manifests-reconcile-timeout", "90s",
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"--context", "lab", "create", "--raw", apiPath + "kubernetesupgrades?dryRun=All", "-f", "-"}; !reflect.DeepEqual(call.Args, want) {
		t.Fatalf("got %q, want %q", call.Args, want)
	}
	want := map[string]any{
		"fromVersion":            "1.37.4",
		"toVersion":              "1.38.1",
		"prePullImages":          false,
		"upgradeKubelet":         false,
		"kubeletImage":           "mirror.example.com/kubelet",
		"apiServerImage":         "mirror.example.com/kube-apiserver",
		"controllerManagerImage": "mirror.example.com/kube-controller-manager",
		"schedulerImage":         "mirror.example.com/kube-scheduler",
		"proxyImage":             "mirror.example.com/kube-proxy",
		"manifests": map[string]any{
			"force":            true,
			"noPrune":          true,
			"inventoryPolicy":  "AdoptAll",
			"reconcileTimeout": "1m30s",
		},
	}
	if spec := kubernetesUpgradeSpec(t, call); !reflect.DeepEqual(spec, want) {
		t.Fatalf("got %v, want %v", spec, want)
	}
}

func TestKubernetesUpgradeNotesThatOneNodeIsNotNeeded(t *testing.T) {
	call, err := parse(t, []string{"upgrade-k8s", "-n", "cp-1", "--to", "1.38.1", "--manifests-reconcile-timeout", "0s"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call.Note, "--nodes is not needed") {
		t.Fatalf("got note %q, want one that says --nodes is not needed", call.Note)
	}
	manifests, _ := kubernetesUpgradeSpec(t, call)["manifests"].(map[string]any)
	if manifests["reconcileTimeout"] != "0s" {
		t.Fatalf("got manifests %v, want reconcileTimeout 0s, which skips the wait", manifests)
	}
	var stderr bytes.Buffer
	if err := announce(&stderr, call); err != nil {
		t.Fatal(err)
	}
	// the note follows the kubectl command, which stays the first line
	lines := strings.Split(stderr.String(), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "printf ") || !strings.Contains(lines[0], "| kubectl create --raw") ||
		!strings.HasPrefix(lines[1], "note: --nodes is not needed") {
		t.Fatalf("got stderr %q, want the kubectl command and then the note", stderr.String())
	}
}

func TestKubernetesUpgradeRejections(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no target version", []string{"upgrade-k8s"}, "needs --to"},
		{"several nodes", []string{"upgrade-k8s", "-n", "cp-1,cp-2", "--to", "1.38.1"}, "at most one --nodes"},
		{"positional argument", []string{"upgrade-k8s", "--to", "1.38.1", "now"}, "no positional arguments"},
		{"control plane endpoint", []string{"upgrade-k8s", "--to", "1.38.1", "--endpoint", "https://10.5.0.2:6443"}, "endpoint in its machine configuration"},
		{"documentation comments", []string{"upgrade-k8s", "--to", "1.38.1", "--with-docs=false"}, "without adding documentation"},
		{"example comments", []string{"upgrade-k8s", "--to", "1.38.1", "--with-examples"}, "without adding examples"},
		{"legacy credentials", []string{"upgrade-k8s", "--to", "1.38.1", "--talosconfig", "secret"}, "KUBECONFIG"},
		{"bad reconcile timeout", []string{"upgrade-k8s", "--to", "1.38.1", "--manifests-reconcile-timeout", "soon"}, "invalid argument"},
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
