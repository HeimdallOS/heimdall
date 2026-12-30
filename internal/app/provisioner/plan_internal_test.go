// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provisioner

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
)

func inPhase(name, instance string, phase etcd.MembershipPhase) Machine {
	return Machine{Name: name, Instance: instance, Address: "10.0.0.1", Etcd: &etcd.MembershipStatusSpec{Phase: phase}}
}

func withID(m Machine) Machine {
	m.Etcd.MemberID = "34db868c468fc273"

	return m
}

func silent(name, instance string) Machine { return Machine{Name: name, Instance: instance} }

func TestBootstrapTarget(t *testing.T) {
	const (
		preparing = etcd.MembershipPhasePreparing
		joining   = etcd.MembershipPhaseJoining
		learner   = etcd.MembershipPhaseLearner
		member    = etcd.MembershipPhaseMember
	)

	three := map[string]string{"a": "a1", "b": "b1", "c": "c1"}

	for _, test := range []struct {
		name     string
		recorded map[string]string
		machines []Machine
		want     string
	}{
		{name: "waits for the first machine", machines: []Machine{silent("a", "a1"), inPhase("b", "b1", joining)}},
		{name: "waits while the first machine prepares", machines: []Machine{inPhase("a", "a1", preparing)}},
		{name: "starts a new cluster without waiting for the other machines", machines: []Machine{inPhase("a", "a1", joining), silent("b", "")}, want: "a"},
		{name: "asks the recorded machine again when it still waits", recorded: map[string]string{"a": "a1"}, machines: []Machine{inPhase("a", "a1", joining)}, want: "a"},
		{name: "leaves a running cluster alone", recorded: three, machines: []Machine{inPhase("a", "a1", member), inPhase("b", "b1", member), inPhase("c", "c1", member)}},
		{name: "lets a replaced first machine join the members", recorded: three, machines: []Machine{inPhase("a", "a2", joining), inPhase("b", "b1", member), inPhase("c", "c1", member)}},
		{name: "does not trust an empty record when another machine is a learner", machines: []Machine{inPhase("a", "a1", joining), inPhase("b", "b1", learner)}},
		{name: "waits for a member that does not answer", recorded: three, machines: []Machine{inPhase("a", "a2", joining), silent("b", "b1"), inPhase("c", "c2", joining)}},
		{name: "waits for a member that restarts", recorded: three, machines: []Machine{inPhase("a", "a2", joining), inPhase("b", "b1", preparing), inPhase("c", "c2", joining)}},
		{name: "waits while it can't see what became of a member", recorded: three, machines: []Machine{inPhase("a", "a2", joining), silent("b", ""), inPhase("c", "c2", joining)}},
		{name: "starts again when every member lost its disk", recorded: three, machines: []Machine{inPhase("a", "a2", joining), inPhase("b", "b2", joining), inPhase("c", "c2", joining)}, want: "a"},
		{name: "waits for a new instance of a member to answer", recorded: three, machines: []Machine{inPhase("a", "a2", joining), silent("b", "b2"), inPhase("c", "c2", joining)}},
		{name: "waits for machines that are not on record and do not answer", recorded: map[string]string{"a": "a1"}, machines: []Machine{inPhase("a", "a2", joining), silent("b", "b1"), silent("c", "c1")}},
		{name: "waits for a machine that is not on record and restarts", recorded: map[string]string{"a": "a1"}, machines: []Machine{inPhase("a", "a2", joining), inPhase("b", "b1", preparing), inPhase("c", "c1", joining)}},
		{name: "leaves a joining machine alone that has a member ID", machines: []Machine{withID(inPhase("a", "a1", joining))}},
		{name: "does not start a cluster beside a joining machine that has a member ID", machines: []Machine{inPhase("a", "a1", joining), withID(inPhase("b", "b1", joining))}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := ""
			if target := bootstrapTarget(test.recorded, test.machines); target != nil {
				got = target.Name
			}

			assert.Equal(t, test.want, got)
		})
	}
}

func TestMembersAfterKeepsMachinesThatDoNotAnswer(t *testing.T) {
	recorded := map[string]string{"a": "a1", "b": "b1"}
	machines := []Machine{silent("a", "a1"), inPhase("b", "b2", etcd.MembershipPhaseLearner), inPhase("c", "c1", etcd.MembershipPhaseJoining)}

	assert.Equal(t, map[string]string{"a": "a1", "b": "b2"}, membersAfter(recorded, machines))
	assert.Equal(t, map[string]string{"a": "a1", "b": "b1"}, recorded, "the record is not changed in place")
}

func TestLostData(t *testing.T) {
	const (
		joining = etcd.MembershipPhaseJoining
		member  = etcd.MembershipPhaseMember
	)

	three := map[string]string{"a": "a1", "b": "b1", "c": "c1"}

	assert.Equal(t, []string{"a", "b"}, lostData(three, []Machine{inPhase("a", "a2", joining), inPhase("b", "b2", joining), inPhase("c", "c1", member)}))
	assert.Nil(t, lostData(three, []Machine{inPhase("a", "a2", joining), inPhase("b", "b1", member), inPhase("c", "c1", member)}), "two of three have a quorum")
	assert.Nil(t, lostData(three, []Machine{inPhase("a", "a2", joining), silent("b", "b2"), inPhase("c", "c1", member)}), "a machine that starts may not have lost anything")
	assert.Nil(t, lostData(three, []Machine{inPhase("a", "a2", joining), inPhase("b", "b2", joining), inPhase("c", "c2", joining)}), "an empty cluster starts")
	assert.Nil(t, lostData(nil, []Machine{inPhase("a", "a1", joining)}))
}
