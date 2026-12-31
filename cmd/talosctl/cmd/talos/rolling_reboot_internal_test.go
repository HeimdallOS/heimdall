// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

func TestBatchesOf(t *testing.T) {
	for _, tc := range []struct {
		name     string
		nodes    []string
		types    []machine.Type
		expected [][]string
	}{
		{
			"control plane nodes one by one, workers together at the end",
			[]string{"w1", "cp1", "w2", "cp2", "cp3"},
			[]machine.Type{machine.TypeWorker, machine.TypeControlPlane, machine.TypeWorker, machine.TypeInit, machine.TypeControlPlane},
			[][]string{{"cp1"}, {"cp2"}, {"cp3"}, {"w1", "w2"}},
		},
		{"only workers", []string{"w1", "w2"}, []machine.Type{machine.TypeWorker, machine.TypeWorker}, [][]string{{"w1", "w2"}}},
		{"only control plane nodes", []string{"cp1", "cp2"}, []machine.Type{machine.TypeControlPlane, machine.TypeControlPlane}, [][]string{{"cp1"}, {"cp2"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, batchesOf(tc.nodes, tc.types))
		})
	}
}

func TestRunBatches(t *testing.T) {
	broken := errors.New("broken")
	batches := [][]string{{"cp1"}, {"cp2"}, {"w1", "w2"}}

	for _, tc := range []struct {
		name          string
		failingReboot string
		failingEtcd   string
		interruptedAt string
		expected      []string
		err           error
	}{
		{
			name:     "waits for etcd before the next reboot",
			expected: []string{"reboot cp1", "etcd cp1", "reboot cp2", "etcd cp2", "reboot w1 w2"},
		},
		{
			name:          "node does not come back",
			failingReboot: "cp1",
			expected:      []string{"reboot cp1"},
			err:           broken,
		},
		{
			name:        "etcd does not come back",
			failingEtcd: "cp1",
			expected:    []string{"reboot cp1", "etcd cp1"},
			err:         broken,
		},
		{
			name:          "interrupted, which the tracker does not report as an error",
			interruptedAt: "cp1",
			expected:      []string{"reboot cp1"},
			err:           context.Canceled,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			var calls []string

			err := runBatches(ctx, batches,
				func(_ context.Context, nodes []string) error {
					call := "reboot"
					for _, node := range nodes {
						call += " " + node
					}

					calls = append(calls, call)

					if slices.Contains(nodes, tc.interruptedAt) {
						cancel()
					}

					if slices.Contains(nodes, tc.failingReboot) {
						return broken
					}

					return nil
				},
				func(_ context.Context, node string) error {
					calls = append(calls, "etcd "+node)

					if node == tc.failingEtcd {
						return broken
					}

					return nil
				},
			)

			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.expected, calls)
		})
	}
}

func TestCheckEtcdStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status *machineapi.EtcdMemberStatus
		err    string
	}{
		{"member of a working cluster", &machineapi.EtcdMemberStatus{Leader: 1}, ""},
		{"no contact with the other members", &machineapi.EtcdMemberStatus{}, "no leader"},
		{"learner", &machineapi.EtcdMemberStatus{Leader: 1, IsLearner: true}, "learner"},
		{"alarm", &machineapi.EtcdMemberStatus{Leader: 1, Errors: []string{"NOSPACE"}}, "NOSPACE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkEtcdStatus(&machineapi.EtcdStatusResponse{Messages: []*machineapi.EtcdStatus{{MemberStatus: tc.status}}})
			if tc.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.err)
			}
		})
	}

	require.Error(t, checkEtcdStatus(&machineapi.EtcdStatusResponse{}))
}
