// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package quorum keeps etcd from losing its quorum when control plane nodes are stopped.
//
// Before a node stops its etcd, it writes a note to etcd that says so. It counts the members which
// stay up without this node and without the nodes which have such a note, and refuses to stop when
// they are too few. The note is written only if no other node has written one since the count
// started, so two nodes which are stopped at the same moment cannot both rely on each other.
//
// The note stays until etcd on the node has stopped. From then on the member does not answer, and
// the other nodes count it as down.
package quorum

import (
	"fmt"
	"slices"
	"strings"
)

// Action is what is going to stop the node.
type Action struct {
	// Name completes the sentence "refusing to ...".
	Name string
	// Returns is set when the node comes back on its own with its etcd data.
	Returns bool
	// Leaves is set when the node leaves the etcd cluster before it stops.
	Leaves bool
}

// The actions which stop a node and keep its data.
var (
	Reboot   = Action{Name: "reboot", Returns: true}
	Rollback = Action{Name: "roll back", Returns: true}
	Upgrade  = Action{Name: "upgrade", Returns: true}
	Shutdown = Action{Name: "shut down"}
)

// Reset returns the action for a reset.
//
// The node leaves etcd first when leaves is set. Otherwise it comes back as the same member only if
// it reboots and keeps its etcd data, which returns says.
func Reset(leaves, returns bool) Action {
	return Action{Name: "reset", Leaves: leaves, Returns: returns && !leaves}
}

// Member is a voting member of the etcd cluster.
type Member struct {
	// Name is the name of the node, or the ID of a member which has never started.
	Name string
	// ClientURLs is where the member answers.
	ClientURLs []string
	// ID is the etcd member ID.
	ID uint64
}

// Note says that a node is about to stop its etcd member.
type Note struct {
	// Action is the name of the action which stops it.
	Action string `json:"action"`
	// MemberID is the etcd member ID. It is the key of the note, so it is not repeated in the value.
	MemberID uint64 `json:"-"`
}

// census is what a node knows about etcd before it stops.
type census struct {
	// down maps the ID of a member which does not take part in the quorum to the reason.
	down map[uint64]string
	// notes maps the ID of a member which is about to stop to its note.
	notes map[uint64]Note
	// voters lists all voting members.
	voters []Member
	// self is the member of this node.
	self uint64
}

// verdict is the outcome of the count.
type verdict struct {
	// refusal says why the node must not stop, or is empty.
	refusal string
	// warning says what happens to etcd although the node may stop, or is empty.
	warning string
	// exempt is set when the node does not matter to the quorum, so it needs no note.
	exempt bool
}

// others counts the other members which stay up, and says why the rest does not.
func (c census) others() (up int, gone []string) {
	for _, m := range c.voters {
		if m.ID == c.self {
			continue
		}

		note, leaving := c.notes[m.ID]
		reason, down := c.down[m.ID]

		switch {
		case leaving:
			gone = append(gone, fmt.Sprintf("%s is about to %s", m.Name, note.Action))
		case down:
			gone = append(gone, fmt.Sprintf("%s is down: %s", m.Name, reason))
		default:
			up++
		}
	}

	return up, gone
}

func quorumOf(members int) int {
	return members/2 + 1
}

// judge decides if the node may stop.
//
// It is only asked while etcd has a quorum, see Guard.Enter.
func (c census) judge(action Action) verdict {
	if !slices.ContainsFunc(c.voters, func(m Member) bool { return m.ID == c.self }) {
		return verdict{exempt: true}
	}

	if len(c.voters) == 1 {
		// etcd is down while its only node is down, whatever the order: there is nothing to coordinate
		return verdict{exempt: true, warning: "this node has the only etcd member"}
	}

	up, gone := c.others()

	total := len(c.voters)
	if action.Leaves {
		total--
	}

	if up >= quorumOf(total) {
		return verdict{}
	}

	if len(c.voters) == 2 && up == 1 && action.Returns {
		// a cluster with two members cannot lose either of them, so refusing would mean that nobody
		// can ever reboot or upgrade it
		return verdict{warning: "etcd has only two members"}
	}

	refusal := fmt.Sprintf("etcd has %d voting members", total)
	if action.Leaves {
		refusal = fmt.Sprintf("without this node etcd has %d voting members", total)
	}

	refusal += fmt.Sprintf(" and needs %d of them, but only %d would be up", quorumOf(total), up)

	if len(gone) > 0 {
		refusal += " (" + strings.Join(gone, "; ") + "); try again when more members are up"
	}

	return verdict{refusal: refusal}
}
