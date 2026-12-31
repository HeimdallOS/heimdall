// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fakeKubectl answers the commands of upgrade-k8s as kube-apiserver with the node API would:
// each command takes the next of its answers, and the last answer repeats.
type fakeKubectl struct {
	answers map[string][]fakeAnswer
	calls   [][]string
}

type fakeAnswer struct {
	stdout string
	err    error
}

// command names a call by its kubectl command without the context: "create", "get" or "log".
func command(args []string) string {
	for i, arg := range args {
		switch arg {
		case "create":
			return "create"
		case "get":
			if i+2 < len(args) && strings.Contains(args[i+2], "/log?") {
				return "log"
			}
			return "get"
		}
	}
	return strings.Join(args, " ")
}

func (f *fakeKubectl) run(_ context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	f.calls = append(f.calls, args)
	name := command(args)
	answers := f.answers[name]
	if len(answers) == 0 {
		return fmt.Errorf("the fake kubectl has no answer for %q", args)
	}
	answer := answers[0]
	if len(answers) > 1 {
		f.answers[name] = answers[1:]
	}
	if stdin != nil {
		if _, err := io.ReadAll(stdin); err != nil {
			return err
		}
	}
	if answer.err != nil {
		fmt.Fprintln(stderr, "Unable to connect to the server: EOF") //nolint:errcheck
		return answer.err
	}
	_, err := io.WriteString(stdout, answer.stdout)
	return err
}

func upgradeObject(phase, message, timeout string) string {
	return fmt.Sprintf(`{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"KubernetesUpgrade","metadata":{"name":"kubernetes-upgrade-abcde"},`+
		`"spec":{"toVersion":"1.38.1","timeout":%q},"status":{"phase":%q,"message":%q}}`, timeout, phase, message)
}

func fastWait(t *testing.T) {
	t.Helper()
	interval, margin := kubernetesUpgradePollInterval, kubernetesUpgradeWaitMargin
	kubernetesUpgradePollInterval, kubernetesUpgradeWaitMargin = time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { kubernetesUpgradePollInterval, kubernetesUpgradeWaitMargin = interval, margin })
}

func runAlias(t *testing.T, kubectl *fakeKubectl, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	// a wait that does not end by itself fails the test rather than hang it
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var out, errOut bytes.Buffer
	err = runWith(ctx, args, nil, &out, &errOut, kubectl.run)
	return out.String(), errOut.String(), err
}

func TestUpgradeK8sWaitsUntilTheUpgradeEnds(t *testing.T) {
	fastWait(t)
	kubectl := &fakeKubectl{answers: map[string][]fakeAnswer{
		"create": {{stdout: upgradeObject("Accepted", "control plane node cp-1 is upgrading Kubernetes", "1h0m0s")}},
		"get": {
			{stdout: upgradeObject("Running", "", "1h0m0s")},
			// kube-apiserver restarts during the upgrade
			{err: errors.New("exit status 1")},
			{stdout: upgradeObject("Running", "", "1h0m0s")},
			{stdout: upgradeObject("Succeeded", "Kubernetes was upgraded from 1.38.0 to 1.38.1", "1h0m0s")},
		},
		"log": {
			{stdout: "discovered controlplane nodes\nupdating \"kube-apiserver\"\n"},
			{stdout: "discovered controlplane nodes\nupdating \"kube-apiserver\"\n < \"172.20.0.2\": successfully updated\n"},
			// the log returns only its newest lines
			{stdout: "updating \"kube-apiserver\"\n < \"172.20.0.2\": successfully updated\nupdating manifests\n"},
		},
	}}

	stdout, stderr, err := runAlias(t, kubectl, "upgrade-k8s", "--context", "lab", "--to", "1.38.1")
	if err != nil {
		t.Fatalf("got %v, want the alias to succeed when the upgrade succeeds; stderr: %s", err, stderr)
	}

	wantLog := "discovered controlplane nodes\nupdating \"kube-apiserver\"\n < \"172.20.0.2\": successfully updated\nupdating manifests\n"
	if !strings.HasSuffix(stdout, wantLog) {
		t.Fatalf("got stdout %q, want each log line printed once after the created object", stdout)
	}

	// the kubectl commands come first, then the commands of the wait, then the result
	for _, want := range []string{
		"| kubectl --context lab create --raw /apis/node.heimdallos.dev/v1alpha1/kubernetesupgrades -f -",
		"kubectl --context lab get --raw /apis/node.heimdallos.dev/v1alpha1/kubernetesupgrades/kubernetes-upgrade-abcde\n",
		"kubectl --context lab get --raw '/apis/node.heimdallos.dev/v1alpha1/kubernetesupgrades/kubernetes-upgrade-abcde/log?tailLines=200'",
		"note: talosctl upgrade-k8s ran until the upgrade ended",
		"Kubernetes upgrade kubernetes-upgrade-abcde succeeded: Kubernetes was upgraded from 1.38.0 to 1.38.1",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("got stderr %q, want it to contain %q", stderr, want)
		}
	}

	for _, call := range kubectl.calls {
		if !reflect.DeepEqual(call[:2], []string{"--context", "lab"}) {
			t.Fatalf("got the call %q without --context lab", call)
		}
	}
}

func TestUpgradeK8sFailsWhenTheUpgradeFails(t *testing.T) {
	fastWait(t)
	kubectl := &fakeKubectl{answers: map[string][]fakeAnswer{
		"create": {{stdout: upgradeObject("Accepted", "", "1h0m0s")}},
		"get":    {{stdout: upgradeObject("Failed", "the upgrade from Kubernetes 1.38.0 to 1.38.1 failed: image not found", "1h0m0s")}},
		"log":    {{stdout: " > \"172.20.0.2\": pre-pulling registry.k8s.io/kube-apiserver:v1.38.1\n"}},
	}}

	stdout, _, err := runAlias(t, kubectl, "upgrade-k8s", "--to", "1.38.1")
	if err == nil || !strings.Contains(err.Error(), "Kubernetes upgrade kubernetes-upgrade-abcde failed: the upgrade from Kubernetes 1.38.0 to 1.38.1 failed: image not found") {
		t.Fatalf("got %v, want the failure of the upgrade", err)
	}
	if !strings.Contains(stdout, "pre-pulling") {
		t.Fatalf("got stdout %q, want the log lines before the failure", stdout)
	}
}

func TestUpgradeK8sDryRun(t *testing.T) {
	fastWait(t)
	cases := []struct {
		name  string
		phase string
		want  string
	}{
		{name: "every check ran", phase: "DryRun"},
		{name: "the checks did not finish", phase: "DryRunIncomplete", want: "the dry run did not finish, so it does not show that the upgrade can run"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kubectl := &fakeKubectl{answers: map[string][]fakeAnswer{
				"create": {{stdout: upgradeObject(tc.phase, "these checks did not run: the diff of the bootstrap manifests", "1h0m0s")}},
			}}
			_, _, err := runAlias(t, kubectl, "upgrade-k8s", "--to", "1.38.1", "--dry-run")
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("got %v, want a dry run that passed to succeed", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
			if len(kubectl.calls) != 1 {
				t.Fatalf("got calls %q, want only the create of the dry run", kubectl.calls)
			}
		})
	}
}

func TestUpgradeK8sStopsWaitingAfterTheRunLimit(t *testing.T) {
	fastWait(t)
	kubectl := &fakeKubectl{answers: map[string][]fakeAnswer{
		"create": {{stdout: upgradeObject("Accepted", "", "20ms")}},
		"get":    {{stdout: upgradeObject("Running", "", "20ms")}},
		"log":    {{stdout: ""}},
	}}

	started := time.Now()
	_, _, err := runAlias(t, kubectl, "upgrade-k8s", "--to", "1.38.1")
	if err == nil || !strings.Contains(err.Error(), "did not end within 70ms; follow it with kubectl get kubernetesupgrade kubernetes-upgrade-abcde") {
		t.Fatalf("got %v, want the alias to stop waiting after the run limit and the margin", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("waited %s, longer than the run limit and the margin", elapsed)
	}
}

func TestNewLogLines(t *testing.T) {
	cases := []struct {
		name          string
		seen, current []string
		want          []string
	}{
		{name: "nothing seen", current: []string{"a", "b"}, want: []string{"a", "b"}},
		{name: "lines appended", seen: []string{"a", "b"}, current: []string{"a", "b", "c"}, want: []string{"c"}},
		{name: "nothing new", seen: []string{"a", "b"}, current: []string{"a", "b"}, want: []string{}},
		{name: "older lines dropped from the tail", seen: []string{"a", "b", "c"}, current: []string{"b", "c", "d"}, want: []string{"d"}},
		{name: "repeated lines", seen: []string{"x", "x"}, current: []string{"x", "x", "x"}, want: []string{"x"}},
		{name: "no overlap", seen: []string{"a"}, current: []string{"b", "c"}, want: []string{"b", "c"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := newLogLines(tc.seen, tc.current); !reflect.DeepEqual(got, tc.want) && len(got)+len(tc.want) != 0 {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
