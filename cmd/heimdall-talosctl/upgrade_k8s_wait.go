// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// These pace and bound the wait for a KubernetesUpgrade; tests shorten them.
var (
	// kubernetesUpgradePollInterval is how often the alias reads the upgrade and its log.
	kubernetesUpgradePollInterval = 5 * time.Second
	// kubernetesUpgradeWaitMargin is how long the alias waits beyond spec.timeout of the
	// upgrade, for the node to write the result and for kube-apiserver to restart.
	kubernetesUpgradeWaitMargin = 10 * time.Minute
)

const (
	// defaultKubernetesUpgradeTimeout is the run limit of the node API when the created object
	// does not name one.
	defaultKubernetesUpgradeTimeout = time.Hour
	// kubernetesUpgradeKind names the kind as kubectl create names what it created.
	kubernetesUpgradeKind = "kubernetesupgrade.node.heimdallos.dev"
	// pollCommandTimeout bounds one kubectl call of the wait.
	pollCommandTimeout = time.Minute
	// maxRefusals is how many answers in a row that will not change, such as NotFound or
	// Forbidden, end the wait.
	maxRefusals = 3
)

// refusals are the kubectl errors that another read does not change: the upgrade is gone, or the
// user may not read it.
var refusals = []string{"(NotFound)", "(Forbidden)", "(Unauthorized)"}

// kubernetesUpgradeWait follows a KubernetesUpgrade after kubectl created it. talosctl
// upgrade-k8s ran the upgrade itself, printed its steps and failed when the upgrade failed, and
// scripts rely on that: the alias reads the object and its log until the upgrade ends, prints
// the new log lines, and fails when the phase is Failed.
type kubernetesUpgradeWait struct {
	dryRun bool
}

// createdUpgrade is what the alias reads of a KubernetesUpgrade.
type createdUpgrade struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Timeout string `json:"timeout"`
	} `json:"spec"`
	Status struct {
		Phase    string `json:"phase"`
		Message  string `json:"message"`
		LogLines int    `json:"logLines"`
	} `json:"status"`
}

func (w *kubernetesUpgradeWait) run(ctx context.Context, call invocation, kubectl kubectlFunc, stdout, stderr io.Writer) error {
	var created bytes.Buffer

	// a dry run prints the object it returns, with the plan, the phase and the message; a real
	// create prints one line as kubectl create does, and the log of the upgrade follows
	out := io.Writer(&created)
	if w.dryRun {
		out = io.MultiWriter(stdout, &created)
	}

	if err := execute(ctx, call, kubectl, nil, out, stderr); err != nil {
		return err
	}

	var upgrade createdUpgrade
	if err := json.Unmarshal(created.Bytes(), &upgrade); err != nil {
		return fmt.Errorf("reading the KubernetesUpgrade kubectl created: %w", err)
	}

	if w.dryRun {
		if upgrade.Status.Phase == "DryRunIncomplete" {
			return fmt.Errorf("the dry run did not finish, so it does not show that the upgrade can run: %s", upgrade.Status.Message)
		}
		return nil
	}

	if _, err := fmt.Fprintf(stdout, "%s/%s created\n", kubernetesUpgradeKind, upgrade.Metadata.Name); err != nil {
		return fmt.Errorf("printing the created KubernetesUpgrade: %w", err)
	}

	f, err := newUpgradeFollower(contextArgs(call.Args), &upgrade, kubectl, stdout)
	if err != nil {
		return err
	}
	return f.follow(ctx, stderr)
}

// contextArgs returns the arguments before the kubectl command, such as --context NAME, which
// the commands of the wait need as well.
func contextArgs(args []string) []string {
	i := slices.Index(args, "create")
	if i < 0 {
		return nil
	}
	return args[:i]
}

// upgradeFollower reads an upgrade and the log lines it has not printed yet. status.logLines
// counts every line the upgrade logged, so the follower asks the log subresource for the lines
// between the count it printed up to and the count the object reports: each line is printed
// once, even when the upgrade logs between the two reads.
type upgradeFollower struct {
	prefix     []string
	name       string
	objectPath string
	limit      time.Duration
	kubectl    kubectlFunc
	stdout     io.Writer

	// printed is how many log lines were printed.
	printed int
	// refused counts the answers in a row that another read does not change.
	refused int
	lastErr error
}

func newUpgradeFollower(prefix []string, upgrade *createdUpgrade, kubectl kubectlFunc, stdout io.Writer) (*upgradeFollower, error) {
	name := upgrade.Metadata.Name
	if name == "" {
		return nil, errors.New("the KubernetesUpgrade kubectl created has no name")
	}

	timeout := defaultKubernetesUpgradeTimeout
	if upgrade.Spec.Timeout != "" {
		parsed, err := time.ParseDuration(upgrade.Spec.Timeout)
		if err != nil {
			return nil, fmt.Errorf("the KubernetesUpgrade %s has a timeout that is not a duration: %q", name, upgrade.Spec.Timeout)
		}
		timeout = parsed
	}

	return &upgradeFollower{
		prefix:     prefix,
		name:       name,
		objectPath: apiPath + "kubernetesupgrades/" + name,
		limit:      timeout + kubernetesUpgradeWaitMargin,
		kubectl:    kubectl,
		stdout:     stdout,
	}, nil
}

func (f *upgradeFollower) get() invocation {
	return invocation{Args: slices.Concat(f.prefix, []string{"get", "--raw", f.objectPath})}
}

func (f *upgradeFollower) log(until int) invocation {
	return invocation{Args: slices.Concat(f.prefix, []string{"get", "--raw", fmt.Sprintf("%s/log?sinceLine=%d&untilLine=%d", f.objectPath, f.printed, until)})}
}

// follow reads the upgrade and its log until the upgrade ends or its time runs out.
func (f *upgradeFollower) follow(ctx context.Context, stderr io.Writer) error {
	if _, err := fmt.Fprintf(stderr, "%s\n%s\nnote: talosctl upgrade-k8s ran until the upgrade ended, so these two commands run every %s "+
		"until the phase is Succeeded or Failed, for at most %s; the log is read from the count of lines printed so far up to status.logLines\n",
		display(f.get()), display(f.log(0)), kubernetesUpgradePollInterval, f.limit); err != nil {
		return fmt.Errorf("printing the wait commands: %w", err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, f.limit)
	defer cancel()

	for {
		upgrade, err := f.poll(waitCtx)
		if err != nil {
			return err
		}

		if upgrade != nil {
			switch upgrade.Status.Phase {
			case "Succeeded":
				if _, err := fmt.Fprintf(stderr, "Kubernetes upgrade %s succeeded: %s\n", f.name, upgrade.Status.Message); err != nil {
					return fmt.Errorf("printing the result: %w", err)
				}
				return nil
			case "Failed":
				return fmt.Errorf("Kubernetes upgrade %s failed: %s", f.name, upgrade.Status.Message)
			}
		}

		select {
		case <-waitCtx.Done():
			return f.waitEnded(ctx)
		case <-time.After(kubernetesUpgradePollInterval):
		}
	}
}

// poll reads the upgrade and prints its new log lines. It returns nil without an error when the
// upgrade could not be read but may be on the next attempt, as while kube-apiserver restarts,
// and an error when reads keep being refused.
func (f *upgradeFollower) poll(ctx context.Context) (*createdUpgrade, error) {
	raw, err := capture(ctx, f.kubectl, f.get())
	if err != nil {
		return nil, f.failed(err)
	}

	var upgrade createdUpgrade
	if err := json.Unmarshal(raw, &upgrade); err != nil {
		return nil, f.failed(fmt.Errorf("decoding the KubernetesUpgrade: %w", err))
	}

	// a failed read of the log leaves the lines for the next read, and the phase still counts
	if logErr := f.printLog(ctx, upgrade.Status.LogLines); logErr != nil {
		if err := f.failed(logErr); err != nil {
			return nil, err
		}

		return &upgrade, nil
	}

	f.refused = 0

	return &upgrade, nil
}

// printLog prints the log lines from the count already printed up to until.
func (f *upgradeFollower) printLog(ctx context.Context, until int) error {
	if until <= f.printed {
		return nil
	}

	text, err := capture(ctx, f.kubectl, f.log(until))
	if err != nil {
		return err
	}

	if _, err := io.WriteString(f.stdout, string(text)); err != nil {
		return fmt.Errorf("printing the log: %w", err)
	}

	f.printed = until

	return nil
}

// failed remembers a failed read and returns an error once reads were refused maxRefusals times
// in a row; other failures are tried again until the wait ends.
func (f *upgradeFollower) failed(err error) error {
	f.lastErr = err

	if !isRefusal(err) {
		f.refused = 0
		return nil
	}

	f.refused++
	if f.refused < maxRefusals {
		return nil
	}

	return fmt.Errorf("stopped waiting for Kubernetes upgrade %s: kubectl was refused %d times in a row: %w", f.name, f.refused, err)
}

func isRefusal(err error) bool {
	for _, refusal := range refusals {
		if strings.Contains(err.Error(), refusal) {
			return true
		}
	}
	return false
}

// waitEnded explains why the alias stopped waiting while the upgrade may still run.
func (f *upgradeFollower) waitEnded(ctx context.Context) error {
	follow := fmt.Sprintf("follow it with kubectl get kubernetesupgrade %s, or cancel it with kubectl delete kubernetesupgrade %s", f.name, f.name)

	if ctx.Err() != nil {
		return fmt.Errorf("stopped waiting for Kubernetes upgrade %s, which goes on in the cluster; %s", f.name, follow)
	}

	err := fmt.Errorf("Kubernetes upgrade %s did not end within %s; %s", f.name, f.limit, follow)
	if f.lastErr != nil {
		err = fmt.Errorf("%w; the last read failed: %w", err, f.lastErr)
	}
	return err
}

// capture runs one kubectl command of the wait and returns what it printed.
func capture(ctx context.Context, kubectl kubectlFunc, call invocation) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, pollCommandTimeout)
	defer cancel()

	var stdout, stderr bytes.Buffer

	if err := kubectl(ctx, call.Args, nil, &stdout, &stderr); err != nil {
		return nil, fmt.Errorf("%s: %w: %s", display(call), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}
