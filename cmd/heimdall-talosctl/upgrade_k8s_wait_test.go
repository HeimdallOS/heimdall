// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeKubectl answers the commands of upgrade-k8s as kube-apiserver with the node API would:
// each command takes the next of its answers, and the last answer repeats. The log subresource
// is served from log by the line counts in the query, as the node API serves it, unless log
// answers are given.
type fakeKubectl struct {
	answers map[string][]fakeAnswer
	log     []string
	calls   [][]string
}

type fakeAnswer struct {
	stdout string
	err    error
	stderr string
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

func (f *fakeKubectl) next(name string) (fakeAnswer, bool) {
	answers := f.answers[name]
	if len(answers) == 0 {
		return fakeAnswer{}, false
	}
	if len(answers) > 1 {
		f.answers[name] = answers[1:]
	}
	return answers[0], true
}

// logRange serves the lines from sinceLine up to untilLine of the query in the last argument.
func (f *fakeKubectl) logRange(args []string) (fakeAnswer, error) {
	u, err := url.Parse(args[len(args)-1])
	if err != nil {
		return fakeAnswer{}, err
	}
	since, sinceErr := strconv.Atoi(u.Query().Get("sinceLine"))
	until, untilErr := strconv.Atoi(u.Query().Get("untilLine"))
	if sinceErr != nil || untilErr != nil || since > until || until > len(f.log) {
		return fakeAnswer{}, fmt.Errorf("the fake kubectl got a log range it cannot serve: %q", args)
	}
	var text strings.Builder
	for _, line := range f.log[since:until] {
		text.WriteString(line + "\n")
	}
	return fakeAnswer{stdout: text.String()}, nil
}

func (f *fakeKubectl) run(_ context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	f.calls = append(f.calls, args)
	name := command(args)
	answer, ok := f.next(name)
	if !ok && name == "log" {
		var err error
		if answer, err = f.logRange(args); err != nil {
			return err
		}
		ok = true
	}
	if !ok {
		return fmt.Errorf("the fake kubectl has no answer for %q", args)
	}
	if stdin != nil {
		if _, err := io.ReadAll(stdin); err != nil {
			return err
		}
	}
	if answer.err != nil {
		if answer.stderr == "" {
			answer.stderr = "Unable to connect to the server: EOF"
		}
		fmt.Fprintln(stderr, answer.stderr) //nolint:errcheck
		return answer.err
	}
	_, err := io.WriteString(stdout, answer.stdout)
	return err
}

func (f *fakeKubectl) count(name string) int {
	n := 0
	for _, call := range f.calls {
		if command(call) == name {
			n++
		}
	}
	return n
}

func upgradeObject(phase, message, timeout string, logLines int) string {
	return fmt.Sprintf(`{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"KubernetesUpgrade","metadata":{"name":"kubernetes-upgrade-abcde"},`+
		`"spec":{"toVersion":"1.38.1","timeout":%q},"status":{"phase":%q,"message":%q,"logLines":%d}}`, timeout, phase, message, logLines)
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

var notFound = fakeAnswer{
	err:    errors.New("exit status 1"),
	stderr: `Error from server (NotFound): kubernetesupgrades.node.heimdallos.dev "kubernetes-upgrade-abcde" not found`,
}

func TestUpgradeK8sWaitsUntilTheUpgradeEnds(t *testing.T) {
	fastWait(t)
	kubectl := &fakeKubectl{
		log: []string{
			"discovered controlplane nodes",
			`updating "kube-apiserver" to version "1.38.1"`,
			` > "172.20.0.2": waiting for kube-apiserver pod update`,
			` < "172.20.0.2": successfully updated`,
			"updating manifests",
		},
		answers: map[string][]fakeAnswer{
			"create": {{stdout: upgradeObject("Accepted", "control plane node cp-1 is upgrading Kubernetes", "1h0m0s", 0)}},
			"get": {
				{stdout: upgradeObject("Running", "", "1h0m0s", 2)},
				// kube-apiserver restarts during the upgrade
				{err: errors.New("exit status 1")},
				{stdout: upgradeObject("Running", "", "1h0m0s", 2)},
				{stdout: upgradeObject("Running", "", "1h0m0s", 4)},
				{stdout: upgradeObject("Succeeded", "Kubernetes was upgraded from 1.38.0 to 1.38.1", "1h0m0s", 5)},
			},
		},
	}

	stdout, stderr, err := runAlias(t, kubectl, "upgrade-k8s", "--context", "lab", "--to", "1.38.1")
	if err != nil {
		t.Fatalf("got %v, want the alias to succeed when the upgrade succeeds; stderr: %s", err, stderr)
	}

	// one line names the created object, as kubectl create prints it, and the log follows
	if want := "kubernetesupgrade.node.heimdallos.dev/kubernetes-upgrade-abcde created\n" + strings.Join(kubectl.log, "\n") + "\n"; stdout != want {
		t.Fatalf("got stdout %q, want %q", stdout, want)
	}

	// the kubectl commands come first, then the commands of the wait, then the result
	for _, want := range []string{
		"| kubectl --context lab create --raw /apis/node.heimdallos.dev/v1alpha1/kubernetesupgrades -f -",
		"kubectl --context lab get --raw /apis/node.heimdallos.dev/v1alpha1/kubernetesupgrades/kubernetes-upgrade-abcde\n",
		"kubectl --context lab get --raw '/apis/node.heimdallos.dev/v1alpha1/kubernetesupgrades/kubernetes-upgrade-abcde/log?sinceLine=0&untilLine=0'",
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

	// the log is read only when the object reports new lines
	if got := kubectl.count("log"); got != 3 {
		t.Fatalf("got %d reads of the log, want 3, one for each new count of lines", got)
	}
}

func TestUpgradeK8sFailsWhenTheUpgradeFails(t *testing.T) {
	fastWait(t)
	kubectl := &fakeKubectl{
		log: []string{` > "172.20.0.2": pre-pulling registry.k8s.io/kube-apiserver:v1.38.1`},
		answers: map[string][]fakeAnswer{
			"create": {{stdout: upgradeObject("Accepted", "", "1h0m0s", 0)}},
			"get":    {{stdout: upgradeObject("Failed", "the upgrade from Kubernetes 1.38.0 to 1.38.1 failed: image not found", "1h0m0s", 1)}},
		},
	}

	stdout, _, err := runAlias(t, kubectl, "upgrade-k8s", "--to", "1.38.1")
	if err == nil || !strings.Contains(err.Error(), "Kubernetes upgrade kubernetes-upgrade-abcde failed: the upgrade from Kubernetes 1.38.0 to 1.38.1 failed: image not found") {
		t.Fatalf("got %v, want the failure of the upgrade", err)
	}
	if !strings.Contains(stdout, "pre-pulling") {
		t.Fatalf("got stdout %q, want the log lines before the failure", stdout)
	}
}

func TestUpgradeK8sReadsThePhaseWhenTheLogCannotBeRead(t *testing.T) {
	fastWait(t)
	kubectl := &fakeKubectl{answers: map[string][]fakeAnswer{
		"create": {{stdout: upgradeObject("Accepted", "", "1h0m0s", 0)}},
		"get":    {{stdout: upgradeObject("Failed", "the upgrade failed: image not found", "1h0m0s", 3)}},
		"log":    {{err: errors.New("exit status 1")}},
	}}

	_, _, err := runAlias(t, kubectl, "upgrade-k8s", "--to", "1.38.1")
	if err == nil || !strings.Contains(err.Error(), "Kubernetes upgrade kubernetes-upgrade-abcde failed: the upgrade failed: image not found") {
		t.Fatalf("got %v, want the failure the object reports although its log could not be read", err)
	}
}

func TestUpgradeK8sStopsWhenReadsAreRefused(t *testing.T) {
	fastWait(t)
	for _, tc := range []struct {
		name    string
		answers map[string][]fakeAnswer
		want    string
	}{
		{
			name: "the upgrade was deleted",
			answers: map[string][]fakeAnswer{
				"create": {{stdout: upgradeObject("Accepted", "", "1h0m0s", 0)}},
				"get":    {notFound},
			},
			want: "(NotFound)",
		},
		{
			name: "the log may not be read",
			answers: map[string][]fakeAnswer{
				"create": {{stdout: upgradeObject("Accepted", "", "1h0m0s", 0)}},
				"get":    {{stdout: upgradeObject("Running", "", "1h0m0s", 2)}},
				"log": {{
					err:    errors.New("exit status 1"),
					stderr: `Error from server (Forbidden): kubernetesupgrades.node.heimdallos.dev "kubernetes-upgrade-abcde" is forbidden`,
				}},
			},
			want: "(Forbidden)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kubectl := &fakeKubectl{answers: tc.answers}

			_, _, err := runAlias(t, kubectl, "upgrade-k8s", "--to", "1.38.1")
			if err == nil || !strings.Contains(err.Error(), "kubectl was refused 3 times in a row") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want the wait to stop after three refusals with %s", err, tc.want)
			}
			if got := kubectl.count("get"); got != maxRefusals {
				t.Fatalf("got %d reads of the upgrade, want %d", got, maxRefusals)
			}
		})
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
				"create": {{stdout: upgradeObject(tc.phase, "these checks did not run: the diff of the bootstrap manifests", "1h0m0s", 0)}},
			}}
			stdout, _, err := runAlias(t, kubectl, "upgrade-k8s", "--to", "1.38.1", "--dry-run")
			// a dry run prints the object it returns, with the plan, the phase and the message
			if !strings.Contains(stdout, `"phase":"`+tc.phase+`"`) || !strings.Contains(stdout, "these checks did not run") {
				t.Fatalf("got stdout %q, want the object of the dry run", stdout)
			}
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
		"create": {{stdout: upgradeObject("Accepted", "", "20ms", 0)}},
		"get":    {{stdout: upgradeObject("Running", "", "20ms", 0)}},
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
