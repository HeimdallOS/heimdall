// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package quorum

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// members returns the voting members 1 to n with the names cp-1 to cp-n. This node is cp-1.
func members(n int) []Member {
	names := []string{"cp-1", "cp-2", "cp-3", "cp-4", "cp-5"}
	voters := make([]Member, 0, n)

	for i := range n {
		voters = append(voters, Member{ID: uint64(i + 1), Name: names[i]})
	}

	return voters
}

func TestJudge(t *testing.T) {
	t.Parallel()

	const noAnswer = "no answer in 5s"

	for _, tc := range []struct {
		name    string
		census  census
		action  Action
		refusal string
		warning string
		exempt  bool
	}{
		{
			name:   "one of three nodes may reboot",
			census: census{self: 1, voters: members(3)},
			action: Reboot,
		},
		{
			name:    "a second of three nodes may not reboot while the first one is about to",
			census:  census{self: 1, voters: members(3), notes: map[uint64]Note{2: {Action: "reboot"}}},
			action:  Reboot,
			refusal: "etcd has 3 voting members and needs 2 of them, but only 1 would be up (cp-2 is about to reboot); try again when more members are up",
		},
		{
			name:    "a second of three nodes may not reboot while the first one is down",
			census:  census{self: 1, voters: members(3), down: map[uint64]string{3: noAnswer}},
			action:  Reboot,
			refusal: "etcd has 3 voting members and needs 2 of them, but only 1 would be up (cp-3 is down: no answer in 5s); try again when more members are up",
		},
		{
			name:   "the note of this node does not count against it",
			census: census{self: 1, voters: members(3), notes: map[uint64]Note{1: {Action: "reboot"}}},
			action: Shutdown,
		},
		{
			name:   "the note of a node which is not a member any more does not count",
			census: census{self: 1, voters: members(3), notes: map[uint64]Note{9: {Action: "reset"}}},
			action: Reboot,
		},
		{
			name:   "two of five nodes may stop",
			census: census{self: 1, voters: members(5), notes: map[uint64]Note{2: {Action: "upgrade"}}},
			action: Upgrade,
		},
		{
			name: "a third of five nodes may not stop",
			census: census{
				self: 1, voters: members(5),
				notes: map[uint64]Note{2: {Action: "upgrade"}},
				down:  map[uint64]string{4: noAnswer},
			},
			action:  Upgrade,
			refusal: "etcd has 5 voting members and needs 3 of them, but only 2 would be up (cp-2 is about to upgrade; cp-4 is down: no answer in 5s); try again when more members are up",
		},
		{
			name: "a node which is stopping and does not answer counts once",
			census: census{
				self: 1, voters: members(5),
				notes: map[uint64]Note{2: {Action: "upgrade"}},
				down:  map[uint64]string{2: noAnswer},
			},
			action: Upgrade,
		},
		{
			name:    "one of two nodes may reboot, because nobody could upgrade such a cluster otherwise",
			census:  census{self: 1, voters: members(2)},
			action:  Reboot,
			warning: "etcd has only two members",
		},
		{
			name:    "one of two nodes may not reboot while the other one is about to",
			census:  census{self: 1, voters: members(2), notes: map[uint64]Note{2: {Action: "reboot"}}},
			action:  Reboot,
			refusal: "etcd has 2 voting members and needs 2 of them, but only 0 would be up (cp-2 is about to reboot); try again when more members are up",
		},
		{
			name:    "one of two nodes may not shut down",
			census:  census{self: 1, voters: members(2)},
			action:  Shutdown,
			refusal: "etcd has 2 voting members and needs 2 of them, but only 1 would be up",
		},
		{
			name:    "one of two nodes may not lose its data while it is a member",
			census:  census{self: 1, voters: members(2)},
			action:  Reset(false, false),
			refusal: "etcd has 2 voting members and needs 2 of them, but only 1 would be up",
		},
		{
			name:   "one of two nodes may leave etcd and lose its data",
			census: census{self: 1, voters: members(2)},
			action: Reset(true, true),
		},
		{
			name:    "one of three nodes may not leave etcd while another one is down",
			census:  census{self: 1, voters: members(3), down: map[uint64]string{3: noAnswer}},
			action:  Reset(true, false),
			refusal: "without this node etcd has 2 voting members and needs 2 of them, but only 1 would be up (cp-3 is down: no answer in 5s); try again when more members are up",
		},
		{
			name:    "the only member may stop",
			census:  census{self: 1, voters: members(1)},
			action:  Shutdown,
			warning: "this node has the only etcd member",
			exempt:  true,
		},
		{
			name:   "a node which is not a voting member may stop",
			census: census{voters: members(3), down: map[uint64]string{3: noAnswer}},
			action: Reset(false, false),
			exempt: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, verdict{refusal: tc.refusal, warning: tc.warning, exempt: tc.exempt}, tc.census.judge(tc.action))
		})
	}
}
