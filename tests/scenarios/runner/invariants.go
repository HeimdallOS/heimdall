// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// invariant is one condition that must hold for the whole run.
type invariant struct {
	Text  string
	Name  string
	Op    string
	Value float64
	Unit  string
}

var invariantPattern = regexp.MustCompile(`^([a-z0-9.-]+)(?:\s*(>=|<=)\s*([0-9.]+)\s*([%sm])?)?$`)

var invariantNames = map[string]string{
	"api.available":             ">=",
	"web.available":             ">=",
	"counter.available":         ">=",
	"echo.available":            ">=",
	"etcd.writes-max-gap":       "<=",
	"workloads.no-data-loss":    "",
	"nodes.untouched-no-reboot": "",
	"nodes.no-reboot-loop":      "",
	"logs.no-panics":            "",
}

func parseInvariant(text string) (invariant, error) {
	m := invariantPattern.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return invariant{}, fmt.Errorf("invariant %q: write it as a name, or as a name, >= or <=, and a value such as 99%% or 30s", text)
	}

	op, ok := invariantNames[m[1]]
	if !ok {
		return invariant{}, fmt.Errorf("invariant %q: %s is not a known invariant", text, m[1])
	}

	if op != m[2] {
		if op == "" {
			return invariant{}, fmt.Errorf("invariant %q: %s takes no value", text, m[1])
		}

		return invariant{}, fmt.Errorf("invariant %q: %s needs %s and a value", text, m[1], op)
	}

	inv := invariant{Text: text, Name: m[1], Op: m[2], Unit: m[4]}

	if m[3] != "" {
		v, err := strconv.ParseFloat(m[3], 64)
		if err != nil {
			return invariant{}, fmt.Errorf("invariant %q: %w", text, err)
		}

		if inv.Unit == "m" {
			v *= 60
			inv.Unit = "s"
		}

		inv.Value = v
	}

	return inv, nil
}

// CheckResult is the result of one invariant or success check.
type CheckResult struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
	// Concurrent is set when activity of other actors overlapped the check,
	// so a reader can tell a product failure from interference.
	Concurrent string `json:"concurrent_activity,omitempty"`
}

func (r *Run) checkInvariants(ctx context.Context) []CheckResult {
	out := make([]CheckResult, 0, len(r.sc.invariants))

	for _, inv := range r.sc.invariants {
		res := CheckResult{Name: inv.Text}

		switch inv.Name {
		case "api.available", "web.available", "counter.available", "echo.available":
			probe := strings.TrimSuffix(inv.Name, ".available")

			p := r.probes[probe]
			if p == nil {
				res.Detail = fmt.Sprintf("the scenario has no %s probe; add the workload to setup.workloads", probe)

				break
			}

			st := p.stats(r.outageWindows(probe))
			res.Passed = st.Samples > 0 && st.Availability >= inv.Value
			res.Detail = fmt.Sprintf("%.2f%% of %d requests succeeded outside expected outages; longest failure %.0fs",
				st.Availability, st.Samples, st.LongestOutage)

			if st.FirstError != "" {
				res.Detail += "; first error: " + st.FirstError
			}
		case "etcd.writes-max-gap":
			if r.writer == nil {
				res.Detail = "the scenario does not run the etcd-writer workload"

				break
			}

			r.writer.mu.Lock()
			gap := r.writer.maxGap
			r.writer.mu.Unlock()

			res.Passed = gap.Seconds() <= inv.Value
			res.Detail = fmt.Sprintf("the longest time without an acknowledged write, outside expected outages, was %s", gap.Round(100*time.Millisecond))
		case "workloads.no-data-loss":
			res = r.checkDataLoss(ctx, res)
		case "nodes.untouched-no-reboot":
			res = r.checkUntouched(res)
		case "nodes.no-reboot-loop":
			res = r.checkRebootLoop(res)
		case "logs.no-panics":
			res = r.checkPanics(ctx, res)
		}

		res.Concurrent = r.foreignSummary()
		out = append(out, res)
	}

	return out
}

func (r *Run) checkDataLoss(ctx context.Context, res CheckResult) CheckResult {
	var details []string

	res.Passed = true

	if r.counter != nil {
		r.counter.mu.Lock()
		losses := append([]string(nil), r.counter.Losses...)
		highest, reads := r.counter.Max, r.counter.Reads
		r.counter.mu.Unlock()

		if len(losses) > 0 {
			res.Passed = false
			details = append(details, "counter: "+strings.Join(losses, "; "))
		} else {
			details = append(details, fmt.Sprintf("counter: %d reads, never lower than an earlier read, last value %d", reads, highest))
		}
	}

	if r.writer != nil {
		rep := r.writer.verify(ctx)
		r.writerReport = &rep

		switch {
		case rep.Error != "":
			res.Passed = false
			details = append(details, "etcd-writer: "+rep.Error)
		case len(rep.Missing) > 0:
			res.Passed = false
			details = append(details, fmt.Sprintf("etcd-writer: %d of %d acknowledged writes are missing, first %d", len(rep.Missing), rep.Acknowledged, rep.Missing[0]))
		default:
			d := fmt.Sprintf("etcd-writer: all %d acknowledged writes are present", rep.Acknowledged)
			if rep.LostAfterRestore > 0 {
				d += fmt.Sprintf(", %d writes made after the snapshot were dropped by the restore as expected", rep.LostAfterRestore)
			}

			details = append(details, d)
		}
	}

	if len(details) == 0 {
		details = append(details, "the scenario runs no stateful workload")
	}

	res.Detail = strings.Join(details, "; ")

	return res
}

func (r *Run) checkUntouched(res CheckResult) CheckResult {
	r.boots.mu.Lock()
	defer r.boots.mu.Unlock()

	res.Passed = true

	var bad []string

	for _, n := range r.cl.Nodes {
		if r.isTouched(n.Alias, "reboot") {
			continue
		}

		if boots := len(r.boots.boots[n.Alias]); boots > 1 {
			res.Passed = false
			bad = append(bad, fmt.Sprintf("%s booted %d times", n.Alias, boots-1))
		}
	}

	if res.Passed {
		res.Detail = "no node that the scenario left alone booted again"
	} else {
		res.Detail = "nodes the scenario left alone booted again: " + strings.Join(bad, ", ")
	}

	return res
}

func (r *Run) checkRebootLoop(res CheckResult) CheckResult {
	r.boots.mu.Lock()
	defer r.boots.mu.Unlock()

	res.Passed = true

	var bad []string

	for _, n := range r.cl.Nodes {
		hist := r.boots.boots[n.Alias]
		if len(hist) == 0 {
			res.Passed = false
			bad = append(bad, n.Alias+" never answered on the node API")

			continue
		}

		allowed := 2*r.expectedReboots(n.Alias) + 1
		if len(hist)-1 > allowed {
			res.Passed = false
			bad = append(bad, fmt.Sprintf("%s booted %d times, more than the %d the steps explain", n.Alias, len(hist)-1, allowed))
		}

		if last := hist[len(hist)-1]; time.Since(last.T) < 2*time.Minute && len(hist) > 1 {
			res.Passed = false
			bad = append(bad, n.Alias+" booted again in the last two minutes of the run")
		}
	}

	if res.Passed {
		res.Detail = "every node kept the same boot for at least two minutes at the end"
	} else {
		res.Detail = strings.Join(bad, "; ")
	}

	return res
}

var panicPattern = regexp.MustCompile(`(?i)(kernel panic|\bBUG: |\bOops\b|panic: )`)

func (r *Run) checkPanics(ctx context.Context, res CheckResult) CheckResult {
	res.Passed = true

	var found []string

	for _, n := range r.cl.Nodes {
		for _, svc := range []string{"dmesg", "machined"} {
			text, err := r.nodeLog(ctx, n, svc)
			if err != nil {
				found = append(found, fmt.Sprintf("%s: cannot read %s: %v", n.Alias, svc, err))

				continue
			}

			if line := panicPattern.FindString(text); line != "" {
				res.Passed = false
				idx := strings.Index(text, line)
				end := min(len(text), idx+200)
				found = append(found, fmt.Sprintf("%s %s: %q", n.Alias, svc, text[idx:end]))
			}
		}
	}

	if res.Passed {
		res.Detail = "no panics in the kernel log and the machined log of any node"
		if len(found) > 0 {
			res.Detail += " that could be read; " + strings.Join(found, "; ")
		}
	} else {
		res.Detail = strings.Join(found, "; ")
	}

	return res
}

// nodeLog reads the kernel log or the log of a service of a node.
func (r *Run) nodeLog(ctx context.Context, n *Node, svc string) (string, error) {
	args := []string{"-e", n.IP, "-n", n.IP, "logs", svc}
	if svc == "dmesg" {
		args = []string{"-e", n.IP, "-n", n.IP, "dmesg"}
	}

	return Quiet(ctx, 2*time.Minute, r.opts.Talosctl, args...)
}
