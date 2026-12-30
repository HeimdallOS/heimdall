// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provisioner

import (
	"maps"
	"time"

	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
)

// Machine is what the provisioner sees of one control plane machine in one look.
type Machine struct {
	Name string
	// Instance identifies the pod that runs the machine; it is empty while there is none. A new
	// instance has an empty disk, unless the disk is a volume.
	Instance string
	// Address is empty until the machine runs.
	Address string
	// Started is when the instance began to run.
	Started time.Time
	// Etcd is the etcd membership the machine reports, nil when it did not answer.
	Etcd *etcd.MembershipStatusSpec
	// Problem is why the machine did not answer.
	Problem error
}

// waits reports whether the machine has no etcd data and waits to join a cluster or to start one.
func (m Machine) waits() bool {
	return m.Etcd != nil && m.Etcd.Phase == etcd.MembershipPhaseJoining && m.Etcd.MemberID == ""
}

// holdsData reports whether the machine is part of an etcd cluster.
func (m Machine) holdsData() bool {
	if m.Etcd == nil {
		return false
	}

	switch m.Etcd.Phase {
	case etcd.MembershipPhaseLearner, etcd.MembershipPhaseMember, etcd.MembershipPhaseLeaving:
		return true
	case etcd.MembershipPhasePreparing, etcd.MembershipPhaseJoining:
		// The cluster has accepted a machine that knows its member ID.
		return m.Etcd.MemberID != ""
	case etcd.MembershipPhaseLeft:
		return false
	default:
		return false
	}
}

func (m Machine) state() string {
	switch {
	case m.Address == "":
		return "not started"
	case m.Etcd == nil:
		return "does not answer yet"
	default:
		return "etcd: " + m.Etcd.Phase.String()
	}
}

// membersAfter returns the record of the machines that hold etcd data, by name, with the instance
// each of them had, after a look at the machines.
func membersAfter(recorded map[string]string, machines []Machine) map[string]string {
	members := maps.Clone(recorded)
	if members == nil {
		members = map[string]string{}
	}

	for _, m := range machines {
		if m.holdsData() {
			members[m.Name] = m.Instance
		}
	}

	return members
}

// bootstrapTarget returns the machine to start a new etcd cluster on, or nil when there is, or may
// be, a cluster already.
//
// A second bootstrap would split the cluster in two, so doubt means no. Once a machine is on
// record, every machine that runs has to say itself that it has no data: a machine that does not
// answer may have joined since the last look. A recorded machine that does not run may come back
// with its data.
func bootstrapTarget(recorded map[string]string, machines []Machine) *Machine {
	if len(machines) == 0 || !machines[0].waits() {
		return nil
	}

	for _, m := range machines {
		if m.holdsData() {
			return nil
		}

		_, wasMember := recorded[m.Name]
		if len(recorded) > 0 && !m.waits() && (wasMember || m.Instance != "") {
			return nil
		}
	}

	return &machines[0]
}

// lostData returns the recorded machines that came back without their data, when they are so many
// that the others have no quorum but still hold what the cluster held.
func lostData(recorded map[string]string, machines []Machine) []string {
	var lost []string

	for _, m := range machines {
		if instance, wasMember := recorded[m.Name]; wasMember && instance != m.Instance && m.waits() {
			lost = append(lost, m.Name)
		}
	}

	if len(lost) == len(recorded) || 2*(len(recorded)-len(lost)) > len(recorded) {
		return nil
	}

	return lost
}
