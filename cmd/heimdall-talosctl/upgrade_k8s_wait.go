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
	// kubernetesUpgradeLogTail is how many of the newest log lines each read asks for.
	kubernetesUpgradeLogTail = 200
	// pollCommandTimeout bounds one kubectl call of the wait.
	pollCommandTimeout = time.Minute
)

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
		Phase   string `json:"phase"`
		Message string `json:"message"`
	} `json:"status"`
}

func (w *kubernetesUpgradeWait) run(ctx context.Context, call invocation, kubectl kubectlFunc, stdout, stderr io.Writer) error {
	var created bytes.Buffer

	if err := execute(ctx, call, kubectl, nil, io.MultiWriter(stdout, &created), stderr); err != nil {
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

	return w.follow(ctx, contextArgs(call.Args), &upgrade, kubectl, stdout, stderr)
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

// follow reads the upgrade and its log until the upgrade ends or its time runs out.
func (w *kubernetesUpgradeWait) follow(ctx context.Context, prefix []string, upgrade *createdUpgrade, kubectl kubectlFunc, stdout, stderr io.Writer) error {
	name := upgrade.Metadata.Name
	if name == "" {
		return errors.New("the KubernetesUpgrade kubectl created has no name")
	}

	timeout := defaultKubernetesUpgradeTimeout
	if upgrade.Spec.Timeout != "" {
		parsed, err := time.ParseDuration(upgrade.Spec.Timeout)
		if err != nil {
			return fmt.Errorf("the KubernetesUpgrade %s has a timeout that is not a duration: %q", name, upgrade.Spec.Timeout)
		}
		timeout = parsed
	}
	limit := timeout + kubernetesUpgradeWaitMargin

	objectPath := apiPath + "kubernetesupgrades/" + name
	get := invocation{Args: slices.Concat(prefix, []string{"get", "--raw", objectPath})}
	log := invocation{Args: slices.Concat(prefix, []string{"get", "--raw", fmt.Sprintf("%s/log?tailLines=%d", objectPath, kubernetesUpgradeLogTail)})}

	if _, err := fmt.Fprintf(stderr, "%s\n%s\nnote: talosctl upgrade-k8s ran until the upgrade ended, so these two commands run every %s "+
		"until the phase is Succeeded or Failed, for at most %s\n", display(get), display(log), kubernetesUpgradePollInterval, limit); err != nil {
		return fmt.Errorf("printing the wait commands: %w", err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	var (
		seen    []string
		lastErr error
	)

	for {
		phase, message, err := poll(waitCtx, kubectl, get, log, &seen, stdout)

		switch {
		case err != nil:
			// kube-apiserver restarts during the upgrade, so a failed read is tried again
			lastErr = err
		case phase == "Succeeded":
			if _, err := fmt.Fprintf(stderr, "Kubernetes upgrade %s succeeded: %s\n", name, message); err != nil {
				return fmt.Errorf("printing the result: %w", err)
			}
			return nil
		case phase == "Failed":
			return fmt.Errorf("Kubernetes upgrade %s failed: %s", name, message)
		}

		select {
		case <-waitCtx.Done():
			return waitEnded(ctx, name, limit, lastErr)
		case <-time.After(kubernetesUpgradePollInterval):
		}
	}
}

// waitEnded explains why the alias stopped waiting while the upgrade may still run.
func waitEnded(ctx context.Context, name string, limit time.Duration, lastErr error) error {
	follow := fmt.Sprintf("follow it with kubectl get kubernetesupgrade %s, or cancel it with kubectl delete kubernetesupgrade %s", name, name)

	if ctx.Err() != nil {
		return fmt.Errorf("stopped waiting for Kubernetes upgrade %s, which goes on in the cluster; %s", name, follow)
	}

	err := fmt.Errorf("Kubernetes upgrade %s did not end within %s; %s", name, limit, follow)
	if lastErr != nil {
		err = fmt.Errorf("%w; the last read failed: %w", err, lastErr)
	}
	return err
}

// poll reads the upgrade, then its log, prints the log lines it has not printed yet, and returns
// the phase and the message.
func poll(ctx context.Context, kubectl kubectlFunc, get, log invocation, seen *[]string, stdout io.Writer) (phase, message string, err error) {
	raw, err := capture(ctx, kubectl, get)
	if err != nil {
		return "", "", err
	}

	var upgrade createdUpgrade
	if err := json.Unmarshal(raw, &upgrade); err != nil {
		return "", "", fmt.Errorf("decoding the KubernetesUpgrade: %w", err)
	}

	text, err := capture(ctx, kubectl, log)
	if err != nil {
		return "", "", err
	}

	current := strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")
	if len(text) == 0 {
		current = nil
	}

	for _, line := range newLogLines(*seen, current) {
		if _, err := fmt.Fprintln(stdout, line); err != nil {
			return "", "", fmt.Errorf("printing the log: %w", err)
		}
	}
	*seen = current

	return upgrade.Status.Phase, upgrade.Status.Message, nil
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

// newLogLines returns the lines of current that follow the lines already seen. The log returns
// only its newest lines, so the two overlap where the end of seen meets the start of current.
func newLogLines(seen, current []string) []string {
	for overlap := min(len(seen), len(current)); overlap > 0; overlap-- {
		if slices.Equal(seen[len(seen)-overlap:], current[:overlap]) {
			return current[overlap:]
		}
	}
	return current
}
