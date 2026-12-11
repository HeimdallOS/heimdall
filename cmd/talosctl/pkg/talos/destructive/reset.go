// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package destructive

import (
	"fmt"
	"slices"
	"strings"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// ForceQuorumLossFlag is the reset flag which overrides the etcd quorum check.
const ForceQuorumLossFlag = "--force-quorum-loss"

// ResetOptions mirrors the flags of talosctl reset which decide what is wiped.
type ResetOptions struct {
	Graceful           bool
	Reboot             bool
	Mode               machineapi.ResetRequest_WipeMode
	SystemLabelsToWipe []string
	UserDisksToWipe    []string
}

// EtcdMember is one member of the etcd cluster as a node reports it.
type EtcdMember struct {
	ID       string
	Hostname string
	// Addr is the address of the member's node, taken from its client URLs.
	Addr    string
	Learner bool
	// Down says why the member counts as lost, empty when its node answered
	// the health check or the member was not checked.
	Down string
}

// NodeFacts is what talosctl learned about one node before resetting it.
//
// Empty fields are unknown; Problems says what could not be checked and why.
type NodeFacts struct {
	// Node is the address the command targets.
	Node        string
	Hostname    string
	Version     string
	MachineType machine.Type
	SystemDisk  string
	// EtcdMemberID is the ID of the local etcd member, empty if the node is not a member or it is unknown.
	EtcdMemberID string
	// EtcdMembers is the etcd member list as this node sees it, nil if unknown.
	EtcdMembers []EtcdMember
	// ClusterMembers are the hostnames of all cluster members found by discovery, nil if unknown.
	ClusterMembers []string
	// Problems lists the facts which could not be collected.
	Problems []string
}

func (n NodeFacts) name() string {
	if n.Hostname != "" {
		return n.Hostname
	}

	return n.Node
}

func (n NodeFacts) typeKnown() bool {
	return n.MachineType != machine.TypeUnknown
}

func (n NodeFacts) mayBeEtcdMember() bool {
	return n.EtcdMemberID != "" || n.MachineType.IsControlPlane() || !n.typeKnown()
}

// EtcdImpact is the effect of a reset on the etcd cluster.
type EtcdImpact struct {
	// Known is true when the etcd member list could be read.
	Known bool
	// Members is the number of voting members before the reset.
	Members int
	// Targeted lists the hostnames of voting members which are reset.
	Targeted []string
	// Down lists the voting members which are not reset, but whose node does not
	// answer; they stay registered and do not count for quorum.
	Down []string
	// Unchecked lists the targeted nodes whose etcd membership could not be checked.
	Unchecked []string
	// WholeCluster is true when discovery shows that every node of the cluster is reset.
	WholeCluster bool
}

// Remaining is the number of working voting members left after the reset.
func (e EtcdImpact) Remaining() int { return e.Members - len(e.Targeted) - len(e.Down) }

// Quorum is the number of voting members etcd needs before the reset.
func (e EtcdImpact) Quorum() int { return e.Members/2 + 1 }

// ResetPlan is everything the reset summary shows.
type ResetPlan struct {
	Options ResetOptions
	Nodes   []NodeFacts
	Etcd    EtcdImpact
}

// NewResetPlan assesses the effect of resetting the nodes.
func NewResetPlan(opts ResetOptions, nodes []NodeFacts) ResetPlan {
	return ResetPlan{
		Options: opts,
		Nodes:   nodes,
		Etcd:    assessEtcd(nodes),
	}
}

//nolint:gocyclo
func assessEtcd(nodes []NodeFacts) EtcdImpact {
	var impact EtcdImpact

	var members []EtcdMember

	for _, n := range nodes {
		if n.EtcdMembers != nil {
			members = n.EtcdMembers
			impact.Known = true

			break
		}
	}

	impact.countMembers(members, nodes)

	for _, n := range nodes {
		if !n.mayBeEtcdMember() {
			continue
		}

		if !impact.Known || (n.EtcdMemberID == "" && n.Hostname == "") {
			impact.Unchecked = append(impact.Unchecked, n.name())
		}
	}

	var discovered []string

	for _, n := range nodes {
		if len(n.ClusterMembers) > 0 {
			discovered = n.ClusterMembers

			break
		}
	}

	if len(discovered) > 0 {
		impact.WholeCluster = true

		for _, hostname := range discovered {
			if !slices.ContainsFunc(nodes, func(n NodeFacts) bool { return n.Hostname == hostname }) {
				impact.WholeCluster = false

				break
			}
		}
	}

	return impact
}

func memberName(m EtcdMember) string {
	if m.Hostname != "" {
		return m.Hostname
	}

	return m.ID
}

// downNote names the members which do not answer, for the messages about quorum.
func (e EtcdImpact) downNote() string {
	if len(e.Down) == 0 {
		return ""
	}

	return fmt.Sprintf(" (%s already %s not answer)", strings.Join(e.Down, ", "), verbForm(len(e.Down), "does", "do"))
}

func verbForm(n int, one, many string) string {
	if n == 1 {
		return one
	}

	return many
}

// countMembers counts the voting members and sorts out which of them are reset
// and which are already lost.
func (e *EtcdImpact) countMembers(members []EtcdMember, nodes []NodeFacts) {
	for _, m := range members {
		if m.Learner {
			continue
		}

		e.Members++

		targeted := slices.ContainsFunc(nodes, func(n NodeFacts) bool {
			matched := n.EtcdMemberID != "" && n.EtcdMemberID == m.ID
			// fall back to the hostname, which is the etcd member name, when the local member ID is unknown
			return matched || (n.EtcdMemberID == "" && n.mayBeEtcdMember() && n.Hostname != "" && n.Hostname == m.Hostname)
		})

		switch {
		case targeted:
			e.Targeted = append(e.Targeted, m.Hostname)
		case m.Down != "":
			e.Down = append(e.Down, memberName(m))
		}
	}
}

// Refusal returns why the reset is unsafe, or nil when it is not.
func (p ResetPlan) Refusal() error {
	e := p.Etcd

	if !e.Known || len(e.Targeted) == 0 {
		return nil
	}

	remaining := e.Remaining()

	switch {
	case remaining == 0 && e.WholeCluster:
		return nil
	case len(e.Targeted) == e.Members:
		return fmt.Errorf("refusing to reset: the reset removes every etcd member (%s), "+
			"which destroys the cluster data while other nodes may still belong to the cluster",
			strings.Join(e.Targeted, ", "))
	case remaining < e.Quorum():
		return fmt.Errorf("refusing to reset: etcd would keep %d of %d members%s, "+
			"but it needs %d to keep quorum, so the cluster would stop accepting changes",
			remaining, e.Members, e.downNote(), e.Quorum())
	}

	return nil
}

// Prompt builds the confirmation prompt for the plan.
func (p ResetPlan) Prompt(override bool) Prompt {
	prompt := Prompt{
		Summary:      p.Render(),
		Refusal:      p.Refusal(),
		OverrideFlag: ForceQuorumLossFlag,
		Override:     override,
	}

	if len(p.Nodes) == 1 {
		n := p.Nodes[0]

		if n.Hostname != "" {
			prompt.Expected = n.Hostname
			prompt.Request = fmt.Sprintf("the node name (%s)", n.Hostname)
		} else {
			prompt.Expected = n.Node
			prompt.Request = fmt.Sprintf("the node address (%s)", n.Node)
		}

		return prompt
	}

	prompt.Expected = fmt.Sprintf("reset %d nodes", len(p.Nodes))
	prompt.Request = fmt.Sprintf("%q", prompt.Expected)

	return prompt
}

// Render returns the summary printed before the confirmation.
func (p ResetPlan) Render() string {
	var b strings.Builder

	fmt.Fprintf(&b, "You are about to RESET (wipe) %s:\n", plural(len(p.Nodes), "node", "nodes"))

	for _, n := range p.Nodes {
		b.WriteString("\n")
		p.renderNode(&b, n)
	}

	b.WriteString("\n")

	for _, line := range p.warnings() {
		b.WriteString(line)
		b.WriteString("\n")
	}

	b.WriteString("This cannot be undone.\n")

	return b.String()
}

func (p ResetPlan) renderNode(b *strings.Builder, n NodeFacts) {
	row := func(label, value string) {
		fmt.Fprintf(b, "  %-9s %s\n", label, value)
	}

	row("node", p.describeNode(n))
	row("before", p.describeBefore(n))

	what, meaning := p.describeWipe(n)
	if meaning != "" {
		row("wipes", fmt.Sprintf("%s  (%s)", what, meaning))
	} else {
		row("wipes", what)
	}

	row("after", p.describeAfter())

	if len(n.Problems) > 0 {
		row("unchecked", strings.Join(n.Problems, "; "))
	}
}

func (p ResetPlan) describeNode(n NodeFacts) string {
	var details []string

	if n.Hostname != "" {
		details = append(details, n.Hostname)
	}

	switch {
	case n.MachineType.IsControlPlane():
		details = append(details, "control plane")
	case n.typeKnown():
		details = append(details, "worker")
	default:
		details = append(details, "machine type unknown")
	}

	switch {
	case n.EtcdMemberID != "" && p.Etcd.Known:
		details = append(details, fmt.Sprintf("one of %d etcd members", p.Etcd.Members))
	case n.EtcdMemberID != "":
		details = append(details, "etcd member")
	case slices.Contains(p.Etcd.Targeted, n.Hostname) && n.Hostname != "":
		details = append(details, fmt.Sprintf("one of %d etcd members", p.Etcd.Members))
	}

	if n.Version != "" {
		details = append(details, "version "+n.Version)
	}

	return fmt.Sprintf("%s  (%s)", n.Node, strings.Join(details, ", "))
}

func (p ResetPlan) describeBefore(n NodeFacts) string {
	if !p.Options.Graceful {
		text := "stops all pods without draining the Kubernetes node (--graceful=false)"

		if n.MachineType.IsControlPlane() || n.EtcdMemberID != "" {
			text += "; the etcd member stays registered, remove it afterwards with talosctl etcd remove-member"
		}

		return text
	}

	switch {
	case n.MachineType.IsControlPlane() || n.EtcdMemberID != "":
		return "cordons and drains the Kubernetes node, then removes its etcd member"
	case n.typeKnown():
		return "cordons and drains the Kubernetes node"
	default:
		return "cordons and drains the Kubernetes node, and removes its etcd member if it is a control plane node"
	}
}

var systemLabelMeaning = map[string]string{
	"STATE":     "machine configuration",
	"EPHEMERAL": "etcd data, container images and pod data",
	"META":      "node metadata",
	"BOOT":      "boot loader and kernel",
	"EFI":       "EFI boot files",
}

func (p ResetPlan) wipesSystemDisk() bool {
	return p.Options.Mode != machineapi.ResetRequest_USER_DISKS
}

func (p ResetPlan) wipesLabel(label string) bool {
	if !p.wipesSystemDisk() {
		return false
	}

	return len(p.Options.SystemLabelsToWipe) == 0 || slices.Contains(p.Options.SystemLabelsToWipe, label)
}

func (p ResetPlan) describeWipe(n NodeFacts) (string, string) {
	var what, meaning []string

	if p.wipesSystemDisk() {
		if len(p.Options.SystemLabelsToWipe) == 0 {
			disk := "the whole system disk"
			if n.SystemDisk != "" {
				disk += " " + n.SystemDisk
			}

			what = append(what, disk)
			meaning = append(meaning, "every partition: boot files, machine configuration and all data")
		} else {
			what = append(what, strings.Join(p.Options.SystemLabelsToWipe, ", "))

			for _, label := range p.Options.SystemLabelsToWipe {
				if m, ok := systemLabelMeaning[label]; ok {
					meaning = append(meaning, m)
				} else {
					meaning = append(meaning, "all data in "+label)
				}
			}
		}
	}

	if len(p.Options.UserDisksToWipe) > 0 && p.Options.Mode != machineapi.ResetRequest_SYSTEM_DISK {
		what = append(what, "user disks "+strings.Join(p.Options.UserDisksToWipe, ", "))
		meaning = append(meaning, "all data on the user disks")
	}

	if len(what) == 0 {
		return "no disks (wipe mode user-disks without --user-disks-to-wipe)", ""
	}

	return strings.Join(what, "; "), strings.Join(meaning, "; ")
}

func (p ResetPlan) describeAfter() string {
	bootWiped := p.wipesLabel("BOOT") || p.wipesLabel("EFI")
	configWiped := p.wipesLabel("STATE")

	text := "the node shuts down"
	if p.Options.Reboot {
		text = "the node reboots"
	}

	switch {
	case configWiped && bootWiped:
		text += " and leaves the cluster; with no installed system left, it starts only from installation media or network boot"
	case configWiped && p.Options.Reboot:
		text += " into maintenance mode and leaves the cluster"
	case configWiped:
		text += " and leaves the cluster; when started again, it boots into maintenance mode"
	case bootWiped:
		text += "; with its boot files wiped, it starts only from installation media or network boot"
	case p.Options.Reboot:
		text += " with its machine configuration and rejoins the cluster"
	}

	return text
}

func (p ResetPlan) warnings() []string {
	var lines []string

	e := p.Etcd

	if e.Known && len(e.Targeted) > 0 {
		remaining := e.Remaining()

		switch {
		case remaining == 0 && e.WholeCluster:
			lines = append(lines, "Warning: this resets every node of the cluster. The cluster and its etcd data are destroyed.")
		case len(e.Targeted) == e.Members:
			lines = append(lines, "Warning: after this, no etcd member is left. The cluster loses all its data.")
		case remaining < e.Quorum():
			lines = append(lines, fmt.Sprintf("Warning: after this, etcd will have %d of %d members%s and loses quorum.", remaining, e.Members, e.downNote()))
		case remaining == e.Quorum():
			lines = append(lines, fmt.Sprintf("Warning: after this, etcd will have %d of %d members%s. Losing one more member loses quorum.",
				remaining, e.Members, e.downNote()))
		default:
			lines = append(lines, fmt.Sprintf("After this, etcd will have %d of %d members%s.", remaining, e.Members, e.downNote()))
		}
	}

	if len(e.Unchecked) > 0 {
		lines = append(lines, fmt.Sprintf("Could not check etcd membership of %s, so the etcd quorum check is incomplete.", strings.Join(e.Unchecked, ", ")))
	}

	return lines
}
