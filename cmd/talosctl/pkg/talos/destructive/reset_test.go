// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package destructive_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/destructive"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// fakeNode is a fake node API for one node.
type fakeNode struct {
	unreachable    bool
	version        string
	hostname       string
	machineType    machine.Type
	machineTypeErr error
	systemDisk     string
	memberID       string
	members        []destructive.EtcdMember
	membersErr     error
	cluster        []string
	// down holds the IDs of etcd members whose node does not answer.
	down map[string]bool

	etcdCalls int
}

var errUnavailable = errors.New("rpc error: code = Unavailable desc = connection refused")

func (f *fakeNode) Version(context.Context) (string, error) {
	if f.unreachable {
		return "", errUnavailable
	}

	return f.version, nil
}

func (f *fakeNode) Hostname(context.Context) (string, error) { return f.hostname, nil }

func (f *fakeNode) MachineType(context.Context) (machine.Type, error) {
	return f.machineType, f.machineTypeErr
}

func (f *fakeNode) SystemDisk(context.Context) (string, error) { return f.systemDisk, nil }

func (f *fakeNode) LocalEtcdMemberID(context.Context) (string, error) {
	f.etcdCalls++

	return f.memberID, nil
}

func (f *fakeNode) EtcdMembers(context.Context) ([]destructive.EtcdMember, error) {
	f.etcdCalls++

	return f.members, f.membersErr
}

func (f *fakeNode) ClusterMembers(context.Context) ([]string, error) { return f.cluster, nil }

func (f *fakeNode) EtcdMemberHealth(_ context.Context, m destructive.EtcdMember) error {
	if f.down[m.ID] {
		return errUnavailable
	}

	return nil
}

// markDown makes the node of the etcd member with the ID unreachable for every fake.
func markDown(fakes map[string]*fakeNode, id string) {
	for addr, f := range fakes {
		if f.memberID == id {
			fakes[addr].unreachable = true
		}

		if f.down == nil {
			f.down = map[string]bool{}
		}

		f.down[id] = true
	}
}

// threeNodeCluster returns fakes for a cluster of three control plane nodes and one worker.
func threeNodeCluster() map[string]*fakeNode {
	members := []destructive.EtcdMember{
		{ID: "a1", Hostname: "cp-1"},
		{ID: "b2", Hostname: "cp-2"},
		{ID: "c3", Hostname: "cp-3"},
	}
	cluster := []string{"cp-1", "cp-2", "cp-3", "worker-1"}

	cp := func(hostname, id string) *fakeNode {
		return &fakeNode{
			version:     "v1.12.0",
			hostname:    hostname,
			machineType: machine.TypeControlPlane,
			systemDisk:  "/dev/sda",
			memberID:    id,
			members:     members,
			cluster:     cluster,
		}
	}

	return map[string]*fakeNode{
		"10.5.0.2": cp("cp-1", "a1"),
		"10.5.0.3": cp("cp-2", "b2"),
		"10.5.0.4": cp("cp-3", "c3"),
		"10.5.0.5": {
			version:     "v1.12.0",
			hostname:    "worker-1",
			machineType: machine.TypeWorker,
			systemDisk:  "/dev/sda",
			cluster:     cluster,
		},
	}
}

func collect(t *testing.T, fakes map[string]*fakeNode, nodes ...string) []destructive.NodeFacts {
	t.Helper()

	facts := make([]destructive.NodeFacts, 0, len(nodes))

	for _, node := range nodes {
		facts = append(facts, destructive.CollectNodeFacts(t.Context(), node, fakes[node]))
	}

	return facts
}

func defaultOptions() destructive.ResetOptions {
	return destructive.ResetOptions{Graceful: true, Mode: machineapi.ResetRequest_ALL}
}

func TestRenderSingleControlPlane(t *testing.T) {
	t.Parallel()

	opts := defaultOptions()
	opts.Reboot = true
	opts.SystemLabelsToWipe = []string{"STATE", "EPHEMERAL"}

	plan := destructive.NewResetPlan(opts, collect(t, threeNodeCluster(), "10.5.0.2"))

	assert.Equal(t, `You are about to RESET (wipe) 1 node:

  node      10.5.0.2  (cp-1, control plane, one of 3 etcd members, version v1.12.0)
  before    cordons and drains the Kubernetes node, then removes its etcd member
  wipes     STATE, EPHEMERAL  (machine configuration; etcd data, container images and pod data)
  after     the node reboots into maintenance mode and leaves the cluster

Warning: after this, etcd will have 2 of 3 members. Losing one more member loses quorum.
This cannot be undone.
`, plan.Render())

	require.NoError(t, plan.Refusal())

	prompt := plan.Prompt(false)
	assert.Equal(t, "cp-1", prompt.Expected)
	assert.Equal(t, "the node name (cp-1)", prompt.Request)
}

func TestRenderWorkerWholeDiskShutdown(t *testing.T) {
	t.Parallel()

	fakes := threeNodeCluster()
	plan := destructive.NewResetPlan(defaultOptions(), collect(t, fakes, "10.5.0.5"))

	assert.Equal(t, `You are about to RESET (wipe) 1 node:

  node      10.5.0.5  (worker-1, worker, version v1.12.0)
  before    cordons and drains the Kubernetes node
  wipes     the whole system disk /dev/sda  (every partition: boot files, machine configuration and all data)
  after     the node shuts down and leaves the cluster; with no installed system left, it starts only from installation media or network boot

This cannot be undone.
`, plan.Render())

	require.NoError(t, plan.Refusal())
	assert.Zero(t, fakes["10.5.0.5"].etcdCalls, "a worker is not asked about etcd")
}

func TestRenderNonGracefulUserDisks(t *testing.T) {
	t.Parallel()

	opts := destructive.ResetOptions{
		Graceful:        false,
		Reboot:          true,
		Mode:            machineapi.ResetRequest_USER_DISKS,
		UserDisksToWipe: []string{"/dev/sdb", "/dev/sdc"},
	}

	out := destructive.NewResetPlan(opts, collect(t, threeNodeCluster(), "10.5.0.3")).Render()

	assert.Contains(t, out, "before    stops all pods without draining the Kubernetes node (--graceful=false); "+
		"the etcd member stays registered, remove it afterwards with talosctl etcd remove-member\n")
	assert.Contains(t, out, "wipes     user disks /dev/sdb, /dev/sdc  (all data on the user disks)\n")
	assert.Contains(t, out, "after     the node reboots with its machine configuration and rejoins the cluster\n")
}

// fiveMembers is threeNodeCluster with two more etcd members which are not targeted.
func fiveMembers() map[string]*fakeNode {
	fakes := threeNodeCluster()
	members := slices.Concat(fakes["10.5.0.2"].members, []destructive.EtcdMember{
		{ID: "d4", Hostname: "cp-4"},
		{ID: "e5", Hostname: "cp-5"},
	})

	for _, f := range fakes {
		f.members = members
	}

	return fakes
}

func TestAfterReset(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		reboot bool
		labels []string
		after  string
	}{
		{reboot: true, after: "the node reboots and leaves the cluster; with no installed system left, it starts only from installation media or network boot"},
		{reboot: false, labels: []string{"STATE", "EPHEMERAL"}, after: "the node shuts down and leaves the cluster; when started again, it boots into maintenance mode"},
		{reboot: true, labels: []string{"EPHEMERAL"}, after: "the node reboots with its machine configuration and rejoins the cluster"},
		{reboot: false, labels: []string{"EPHEMERAL"}, after: "the node shuts down"},
		{reboot: true, labels: []string{"BOOT"}, after: "the node reboots; with its boot files wiped, it starts only from installation media or network boot"},
	} {
		opts := defaultOptions()
		opts.Reboot = tt.reboot
		opts.SystemLabelsToWipe = tt.labels

		out := destructive.NewResetPlan(opts, collect(t, threeNodeCluster(), "10.5.0.5")).Render()

		assert.Contains(t, out, "  after     "+tt.after+"\n", "reboot=%v labels=%v", tt.reboot, tt.labels)
	}
}

func TestQuorum(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		fakes   func() map[string]*fakeNode
		nodes   []string
		refuse  string
		warning string
	}{
		{
			name:    "one of three control planes",
			fakes:   threeNodeCluster,
			nodes:   []string{"10.5.0.2"},
			warning: "etcd will have 2 of 3 members. Losing one more member loses quorum.",
		},
		{
			name:    "two of three control planes",
			fakes:   threeNodeCluster,
			nodes:   []string{"10.5.0.2", "10.5.0.3"},
			refuse:  "etcd would keep 1 of 3 members, but it needs 2 to keep quorum",
			warning: "etcd will have 1 of 3 members and loses quorum.",
		},
		{
			name:  "workers only",
			fakes: threeNodeCluster,
			nodes: []string{"10.5.0.5"},
		},
		{
			name:    "five members, two reset",
			fakes:   fiveMembers,
			nodes:   []string{"10.5.0.2", "10.5.0.3"},
			warning: "etcd will have 3 of 5 members. Losing one more member loses quorum.",
		},
		{
			name:    "five members, one reset",
			fakes:   fiveMembers,
			nodes:   []string{"10.5.0.2"},
			warning: "After this, etcd will have 4 of 5 members.\n",
		},
		{
			name: "last control plane of a cluster with a worker",
			fakes: func() map[string]*fakeNode {
				fakes := threeNodeCluster()
				fakes["10.5.0.2"].members = fakes["10.5.0.2"].members[:1]
				fakes["10.5.0.2"].cluster = []string{"cp-1", "worker-1"}

				return fakes
			},
			nodes:   []string{"10.5.0.2"},
			refuse:  "the reset removes every etcd member (cp-1)",
			warning: "no etcd member is left",
		},
		{
			name: "single-node cluster",
			fakes: func() map[string]*fakeNode {
				fakes := threeNodeCluster()
				fakes["10.5.0.2"].members = fakes["10.5.0.2"].members[:1]
				fakes["10.5.0.2"].cluster = []string{"cp-1"}

				return fakes
			},
			nodes:   []string{"10.5.0.2"},
			warning: "this resets every node of the cluster",
		},
		{
			name: "learners do not count",
			fakes: func() map[string]*fakeNode {
				fakes := threeNodeCluster()
				members := slices.Concat(fakes["10.5.0.2"].members, []destructive.EtcdMember{{ID: "d4", Hostname: "cp-4", Learner: true}})

				for _, f := range fakes {
					f.members = members
				}

				return fakes
			},
			nodes:   []string{"10.5.0.2"},
			warning: "etcd will have 2 of 3 members.",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			plan := destructive.NewResetPlan(defaultOptions(), collect(t, tt.fakes(), tt.nodes...))

			if tt.refuse == "" {
				require.NoError(t, plan.Refusal())
			} else {
				require.ErrorContains(t, plan.Refusal(), tt.refuse)
			}

			if tt.warning != "" {
				assert.Contains(t, plan.Render(), tt.warning)
			}
		})
	}
}

func TestUnreachableNode(t *testing.T) {
	t.Parallel()

	fakes := threeNodeCluster()
	fakes["10.5.0.9"] = &fakeNode{unreachable: true}

	plan := destructive.NewResetPlan(defaultOptions(), collect(t, fakes, "10.5.0.9"))
	out := plan.Render()

	assert.Contains(t, out, "  node      10.5.0.9  (machine type unknown)\n")
	assert.Contains(t, out, "  unchecked could not reach the node API: rpc error: code = Unavailable desc = connection refused\n")
	assert.Contains(t, out, "Could not check etcd membership of 10.5.0.9, so the etcd quorum check is incomplete.\n")

	// the facts are incomplete, but the reset is still confirmed, by the node address
	require.NoError(t, plan.Refusal())

	prompt := plan.Prompt(false)
	assert.Equal(t, "10.5.0.9", prompt.Expected)
	assert.Equal(t, "the node address (10.5.0.9)", prompt.Request)
}

func TestEtcdListFailsButQuorumOfOthersStillChecked(t *testing.T) {
	t.Parallel()

	fakes := threeNodeCluster()
	fakes["10.5.0.2"].membersErr = errors.New("etcd is not running")
	fakes["10.5.0.2"].members = nil

	plan := destructive.NewResetPlan(defaultOptions(), collect(t, fakes, "10.5.0.2", "10.5.0.3"))

	// the member list from the second node is used
	require.ErrorContains(t, plan.Refusal(), "etcd would keep 1 of 3 members")
	assert.Contains(t, plan.Render(), "unchecked etcd member list: etcd is not running\n")
}

func TestMultipleNodesPrompt(t *testing.T) {
	t.Parallel()

	plan := destructive.NewResetPlan(defaultOptions(), collect(t, threeNodeCluster(), "10.5.0.2", "10.5.0.5"))
	out := plan.Render()

	assert.True(t, strings.HasPrefix(out, "You are about to RESET (wipe) 2 nodes:\n"))
	assert.Contains(t, out, "10.5.0.2  (cp-1,")
	assert.Contains(t, out, "10.5.0.5  (worker-1,")

	prompt := plan.Prompt(false)
	assert.Equal(t, "reset 2 nodes", prompt.Expected)
	assert.Equal(t, `"reset 2 nodes"`, prompt.Request)
}

func TestNodeTextIsEscaped(t *testing.T) {
	t.Parallel()

	fakes := map[string]*fakeNode{
		"10.5.0.2": {version: "v1\x1b[2J", hostname: "evil\x1b]52;c;aGVsbG8=\x07", machineType: machine.TypeWorker},
	}

	out := destructive.NewResetPlan(defaultOptions(), collect(t, fakes, "10.5.0.2")).Render()

	assert.NotContains(t, out, "\x1b")
	assert.NotContains(t, out, "\x07")
}

// TestResetRefusedWhenAnotherMemberIsDown checks that the quorum check counts
// an etcd member whose node does not answer as lost. Without that, resetting
// cp-1 and then cp-2 with --graceful=false is allowed twice, although cp-1
// stays registered after its reset and etcd is left with one working member
// of three (found by verification/tla/reset-quorum-guard, NoUnforcedQuorumLoss).
func TestResetRefusedWhenAnotherMemberIsDown(t *testing.T) {
	t.Parallel()

	opts := defaultOptions()
	opts.Graceful = false

	fakes := threeNodeCluster()

	first := destructive.NewResetPlan(opts, collect(t, fakes, "10.5.0.2"))
	require.NoError(t, first.Refusal(), "the first reset keeps 2 of 3 members")

	// cp-1 is wiped, its member stays registered
	markDown(fakes, "a1")

	second := destructive.NewResetPlan(opts, collect(t, fakes, "10.5.0.3"))
	require.ErrorContains(t, second.Refusal(), "etcd would keep 1 of 3 members (cp-1 already does not answer)")
	assert.Contains(t, second.Render(), "Warning: after this, etcd will have 1 of 3 members (cp-1 already does not answer) and loses quorum.")

	// with --graceful the leave of cp-2 would be refused by etcd as well
	opts.Graceful = true
	require.Error(t, destructive.NewResetPlan(opts, collect(t, fakes, "10.5.0.3")).Refusal())
}
