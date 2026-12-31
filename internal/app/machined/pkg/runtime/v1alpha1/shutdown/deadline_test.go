// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package shutdown_test

import (
	"bytes"
	"context"
	"errors"
	"log"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime/v1alpha1/shutdown"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

// fakeMachine records what the deadline does to the machine.
type fakeMachine struct {
	mu       sync.Mutex
	rebootCh chan int
	synced   bool
	logs     bytes.Buffer
}

func newFakeMachine() *fakeMachine {
	return &fakeMachine{rebootCh: make(chan int, 1)}
}

func (m *fakeMachine) options() shutdown.Options {
	return shutdown.Options{
		Reboot: func(cmd int) error {
			m.rebootCh <- cmd

			return nil
		},
		Sync: func() {
			m.mu.Lock()
			m.synced = true
			m.mu.Unlock()
		},
		SyncTimeout:      time.Second,
		ProgressInterval: time.Hour,
		Logger:           log.New(&syncWriter{m: m}, "", 0),
	}
}

func (m *fakeMachine) log() string {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.logs.String()
}

type syncWriter struct{ m *fakeMachine }

func (w *syncWriter) Write(p []byte) (int, error) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()

	return w.m.logs.Write(p)
}

// fakeEvents is an event stream which records the published events and delivers no events to watchers.
type fakeEvents struct {
	mu        sync.Mutex
	published []proto.Message
}

func (e *fakeEvents) Watch(f runtime.WatchFunc, _ ...runtime.WatchOptionFunc) error {
	go f(make(chan runtime.EventInfo))

	return nil
}

func (e *fakeEvents) Publish(_ context.Context, msg proto.Message) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.published = append(e.published, msg)
}

func (e *fakeEvents) messages() []string {
	e.mu.Lock()
	defer e.mu.Unlock()

	var messages []string

	for _, msg := range e.published {
		if event, ok := msg.(*machineapi.TaskEvent); ok {
			messages = append(messages, event.GetTask()+": "+event.GetMessage())
		}
	}

	return messages
}

func TestDeadlineFiresAndNamesTheStuckTask(t *testing.T) {
	t.Parallel()

	machine := newFakeMachine()
	events := &fakeEvents{}
	deadline := shutdown.NewDeadline(machine.options())

	deadline.Arm(t.Context(), shutdown.ArmRequest{
		Sequence: "reboot",
		Timeout:  200 * time.Millisecond,
		Cmd:      unix.LINUX_REBOOT_CMD_RESTART,
		Events:   events,
	})

	deadline.Observe(&machineapi.PhaseEvent{Phase: "umount", Action: machineapi.PhaseEvent_START})
	deadline.Observe(&machineapi.TaskEvent{Task: "unmountPodMounts", Action: machineapi.TaskEvent_START})
	deadline.Observe(&machineapi.TaskEvent{Task: "unmountPodMounts", Message: "unmounting /var/lib/kubelet/pods/1/volumes/nfs"})

	select {
	case cmd := <-machine.rebootCh:
		assert.Equal(t, unix.LINUX_REBOOT_CMD_RESTART, cmd)
	case <-time.After(5 * time.Second):
		t.Fatal("the deadline did not reboot the node")
	}

	assert.True(t, machine.synced, "the filesystems must be synced before the reboot")
	assert.Contains(t, machine.log(),
		`the reboot sequence did not stop the node within 200ms; still running: phase "umount" for 0s, task "unmountPodMounts" for 0s `+
			`(last step: unmounting /var/lib/kubelet/pods/1/volumes/nfs); the node reboots now without finishing the sequence`)
	assert.Contains(t, events.messages()[0], "shutdownDeadline: the reboot sequence did not stop the node within 200ms")
}

func TestDeadlineDoesNotFireWhenDisarmed(t *testing.T) {
	t.Parallel()

	machine := newFakeMachine()
	deadline := shutdown.NewDeadline(machine.options())

	deadline.Arm(t.Context(), shutdown.ArmRequest{Sequence: "upgrade", Timeout: 100 * time.Millisecond})
	deadline.Disarm("the upgrade writes the new version to the disk")

	select {
	case <-machine.rebootCh:
		t.Fatal("a disarmed deadline rebooted the node")
	case <-time.After(300 * time.Millisecond):
	}

	assert.Contains(t, machine.log(), "shutdown deadline: stopped, the upgrade writes the new version to the disk")
}

func TestDeadlineKeepsTheEarliestExpiry(t *testing.T) {
	t.Parallel()

	machine := newFakeMachine()
	deadline := shutdown.NewDeadline(machine.options())

	deadline.Arm(t.Context(), shutdown.ArmRequest{Sequence: "reboot", Timeout: 200 * time.Millisecond})
	deadline.Arm(t.Context(), shutdown.ArmRequest{Sequence: "reboot", Timeout: time.Hour})

	select {
	case <-machine.rebootCh:
	case <-time.After(5 * time.Second):
		t.Fatal("arming the deadline again postponed it")
	}
}

func TestDeadlineSequenceFailure(t *testing.T) {
	t.Parallel()

	failure := errors.New("error unmounting /var: device or resource busy")

	t.Run("failed upgrade keeps the node running", func(t *testing.T) {
		t.Parallel()

		machine := newFakeMachine()
		deadline := shutdown.NewDeadline(machine.options())

		deadline.Arm(t.Context(), shutdown.ArmRequest{Sequence: "upgrade", Timeout: 100 * time.Millisecond, KeepRunningOnFailure: true})
		deadline.SequenceFinished("upgrade", failure)

		select {
		case <-machine.rebootCh:
			t.Fatal("the deadline rebooted the node after a failed upgrade")
		case <-time.After(300 * time.Millisecond):
		}
	})

	t.Run("failed reboot still reboots", func(t *testing.T) {
		t.Parallel()

		machine := newFakeMachine()
		deadline := shutdown.NewDeadline(machine.options())

		deadline.Arm(t.Context(), shutdown.ArmRequest{Sequence: "shutdown", Timeout: 100 * time.Millisecond, Cmd: unix.LINUX_REBOOT_CMD_POWER_OFF})
		deadline.SequenceFinished("shutdown", failure)

		select {
		case cmd := <-machine.rebootCh:
			assert.Equal(t, unix.LINUX_REBOOT_CMD_POWER_OFF, cmd)
		case <-time.After(5 * time.Second):
			t.Fatal("the deadline did not power off the node after a failed shutdown")
		}

		assert.Contains(t, machine.log(), "the shutdown sequence failed, the node powers off when the deadline passes")
	})

	t.Run("reboot error is not a failure", func(t *testing.T) {
		t.Parallel()

		machine := newFakeMachine()
		deadline := shutdown.NewDeadline(machine.options())

		deadline.Arm(t.Context(), shutdown.ArmRequest{Sequence: "upgrade", Timeout: 100 * time.Millisecond, KeepRunningOnFailure: true})
		deadline.SequenceFinished("upgrade", runtime.RebootError{Cmd: unix.LINUX_REBOOT_CMD_RESTART})

		select {
		case <-machine.rebootCh:
		case <-time.After(5 * time.Second):
			t.Fatal("the deadline was canceled by a successful upgrade")
		}
	})
}

func TestDeadlineTellsWhenTheNodeStaysUp(t *testing.T) {
	t.Parallel()

	stopped := func(d *shutdown.Deadline) bool {
		select {
		case <-d.Stopped():
			return true
		default:
			return false
		}
	}

	d := shutdown.NewDeadline(newFakeMachine().options())
	assert.True(t, stopped(d), "no sequence is stopping the node")

	d.Arm(t.Context(), shutdown.ArmRequest{Sequence: runtime.SequenceReboot.String(), Timeout: time.Hour})
	waiting := d.Stopped()

	d.SequenceFinished(runtime.SequenceReboot.String(), errors.New("a hook has failed"))
	assert.False(t, stopped(d), "the node still reboots when the deadline passes")

	d.Disarm("an upgrade is writing to the disk")
	assert.True(t, stopped(d))

	_, open := <-waiting
	assert.False(t, open, "who waits learns about it")
}

func TestDeadlineGivesUpOnAHungSync(t *testing.T) {
	t.Parallel()

	machine := newFakeMachine()
	opts := machine.options()
	opts.Sync = func() { select {} }
	opts.SyncTimeout = 50 * time.Millisecond

	deadline := shutdown.NewDeadline(opts)
	deadline.Arm(t.Context(), shutdown.ArmRequest{Sequence: "reboot", Timeout: 50 * time.Millisecond})

	select {
	case <-machine.rebootCh:
	case <-time.After(5 * time.Second):
		t.Fatal("a hung sync blocked the reboot")
	}

	assert.Contains(t, machine.log(), "syncing the filesystems did not finish within 50ms")
}

func TestDeadlineReportsProgress(t *testing.T) {
	t.Parallel()

	machine := newFakeMachine()
	opts := machine.options()
	opts.ProgressInterval = 20 * time.Millisecond

	events := &fakeEvents{}
	deadline := shutdown.NewDeadline(opts)

	deadline.Arm(t.Context(), shutdown.ArmRequest{Sequence: "reboot", Timeout: time.Hour, Events: events})
	t.Cleanup(func() { deadline.Disarm("test finished") })

	deadline.Observe(&machineapi.PhaseEvent{Phase: "drain", Action: machineapi.PhaseEvent_START})
	deadline.Observe(&machineapi.TaskEvent{Task: "cordonAndDrainNode", Action: machineapi.TaskEvent_START})
	deadline.Observe(&machineapi.TaskEvent{Task: "cordonAndDrainNode", Action: machineapi.TaskEvent_STOP})

	require.Eventually(t, func() bool {
		for _, message := range events.messages() {
			if message == `shutdownDeadline: stopping for 0s of 1h0m0s: phase "drain" for 0s, no task is running` {
				return true
			}
		}

		return false
	}, 5*time.Second, 10*time.Millisecond)
}
