// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package action

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
)

func TestHandleTaskEventProgress(t *testing.T) {
	t.Parallel()

	tracker := &nodeTracker{
		ctx:     t.Context(),
		node:    "10.5.0.2",
		tracker: &Tracker{reportCh: make(chan nodeUpdate, 2)},
	}

	require.NoError(t, tracker.handleEvent(client.Event{Payload: &machineapi.TaskEvent{
		Task:   "unmountPodMounts",
		Action: machineapi.TaskEvent_START,
	}}))

	require.NoError(t, tracker.handleEvent(client.Event{Payload: &machineapi.TaskEvent{
		Task:    "shutdownDeadline",
		Action:  machineapi.TaskEvent_START,
		Message: `stopping for 1m30s of 10m0s: phase "umount" for 40s, task "unmountPodMounts" for 40s`,
	}}))

	assert.Equal(t, "task: unmountPodMounts action: START", (<-tracker.tracker.reportCh).update.Message)
	assert.Equal(t, `task: shutdownDeadline: stopping for 1m30s of 10m0s: phase "umount" for 40s, task "unmountPodMounts" for 40s`,
		(<-tracker.tracker.reportCh).update.Message)
}
