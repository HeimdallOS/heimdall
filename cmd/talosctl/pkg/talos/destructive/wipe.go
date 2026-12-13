// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package destructive

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
)

// WipePlan describes a talosctl wipe command before it runs.
type WipePlan struct {
	// Kind and KindPlural name what is wiped, for example "block device" and "block devices".
	Kind       string
	KindPlural string
	// Targets are the names given on the command line.
	Targets []string
	// Nodes are the nodes the command runs on.
	Nodes []string
	// Detail is shown after the targets, for example "wipe method FAST".
	Detail string
	// Consequence says what is lost, as a full sentence.
	Consequence string
	// Devices, when set, are the block devices the wipe hits, as the nodes
	// reported them; the summary lists them with their size, model and state.
	Devices []WipeTarget
}

func (p WipePlan) total() int {
	return len(p.Targets) * len(p.Nodes)
}

// Render returns the summary printed before the confirmation.
func (p WipePlan) Render() string {
	var b strings.Builder

	what := plural(len(p.Targets), p.Kind, p.KindPlural)

	if len(p.Nodes) == 1 {
		fmt.Fprintf(&b, "You are about to WIPE %s on 1 node:\n\n", what)
	} else {
		fmt.Fprintf(&b, "You are about to WIPE %s on each of %d nodes:\n\n", what, len(p.Nodes))
	}

	row := func(label, value string) {
		fmt.Fprintf(&b, "  %-9s %s\n", label, value)
	}

	nodesLabel := "node"
	if len(p.Nodes) > 1 {
		nodesLabel = "nodes"
	}

	row(nodesLabel, cells(p.Nodes))

	targets := cells(p.Targets)
	if p.Detail != "" {
		targets += "  (" + p.Detail + ")"
	}

	targetsLabel := "target"
	if len(p.Targets) > 1 {
		targetsLabel = "targets"
	}

	row(targetsLabel, targets)

	b.WriteString("\n")

	if len(p.Devices) > 0 {
		writeDeviceTable(&b, p.Devices)
		b.WriteString("\n")
	}

	if p.Consequence != "" {
		b.WriteString(p.Consequence)
		b.WriteString(" ")
	}

	b.WriteString("This cannot be undone.\n")

	return b.String()
}

// Prompt builds the confirmation prompt for the plan.
func (p WipePlan) Prompt() Prompt {
	prompt := Prompt{Summary: p.Render()}

	if p.total() == 1 {
		prompt.Expected = safeout.Cell(p.Targets[0])
		prompt.Request = fmt.Sprintf("the name of the %s (%s)", p.Kind, prompt.Expected)

		return prompt
	}

	prompt.Expected = "wipe " + plural(p.total(), p.Kind, p.KindPlural)
	prompt.Request = fmt.Sprintf("%q", prompt.Expected)

	return prompt
}

func writeDeviceTable(b *strings.Builder, devices []WipeTarget) {
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)

	fmt.Fprintln(tw, "  NODE\tDEVICE\tSIZE\tMODEL\tSTATE")

	for _, t := range devices {
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n",
			safeout.Cell(t.Node), safeout.Cell(t.Device.Name), orDash(t.Device.Size), orDash(safeout.Cell(t.Device.Model)), t.Device.State())
	}

	if err := tw.Flush(); err != nil {
		// a strings.Builder does not fail, so this only reports a broken layout
		fmt.Fprintf(b, "  (the device table could not be laid out: %v)\n", err)
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}

	return s
}

func cells(values []string) string {
	escaped := make([]string, 0, len(values))

	for _, v := range values {
		escaped = append(escaped, safeout.Cell(v))
	}

	return strings.Join(escaped, ", ")
}
