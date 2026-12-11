// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package destructive

import (
	"fmt"
	"strings"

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

func cells(values []string) string {
	escaped := make([]string, 0, len(values))

	for _, v := range values {
		escaped = append(escaped, safeout.Cell(v))
	}

	return strings.Join(escaped, ", ")
}
