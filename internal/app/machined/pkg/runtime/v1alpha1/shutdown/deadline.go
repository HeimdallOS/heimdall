// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package shutdown

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

// DeadlineTask is the task name of the events which Deadline publishes.
const DeadlineTask = "shutdownDeadline"

// Default values of the Deadline options.
const (
	defaultProgressInterval = 30 * time.Second
	defaultSyncTimeout      = 30 * time.Second
)

// Options configures a Deadline.
type Options struct {
	// Reboot reboots, halts or powers off the machine; cmd is one of the unix.LINUX_REBOOT_CMD_* values.
	Reboot func(cmd int) error
	// Sync flushes the filesystem buffers to the disks.
	Sync func()
	// SyncTimeout bounds Sync: a sync blocks for as long as an unreachable network filesystem has dirty data.
	SyncTimeout time.Duration
	// ProgressInterval is how often an armed Deadline reports the step the node is waiting for.
	ProgressInterval time.Duration
	// Logger receives the messages of the Deadline.
	Logger *log.Logger
}

// ArmRequest describes the shutdown which a Deadline bounds.
type ArmRequest struct {
	// Sequence is the name of the sequence which arms the deadline.
	Sequence string
	// Timeout is the time the shutdown may take.
	Timeout time.Duration
	// Cmd is what to do when the timeout passes, one of the unix.LINUX_REBOOT_CMD_* values.
	Cmd int
	// KeepRunningOnFailure cancels the deadline when the sequence fails.
	//
	// It is set for an upgrade: an upgrade that fails before it writes the new version leaves the node
	// running the old one, and it must not be rebooted later. A reboot or a shutdown that fails keeps
	// the deadline, so that the node still goes down as it was asked to.
	KeepRunningOnFailure bool
	// Events is the event stream to follow the phases and the tasks of the sequence, and to publish to.
	Events runtime.EventStream
}

// runningTask is a task of the sequence which has started and not finished yet.
type runningTask struct {
	started    time.Time
	waitingFor string
}

// armed is the state of an armed Deadline.
type armed struct {
	request ArmRequest
	ctx     context.Context //nolint:containedctx
	started time.Time
	expires time.Time
	timer   *time.Timer
	stop    chan struct{}
}

// Deadline reboots or powers off the node when the shutdown takes longer than its timeout.
//
// A sequence arms it before it starts to stop anything. From then on it follows the phase and task
// events of the sequence, reports the step the node waits for every ProgressInterval, and when the
// timeout passes it logs that step, syncs the filesystems and reboots or powers off the node
// directly, without waiting for the sequence.
type Deadline struct {
	opts Options

	mu         sync.Mutex
	armed      *armed
	phase      string
	phaseStart time.Time
	tasks      map[string]*runningTask
	fired      bool
}

// NewDeadline creates a Deadline which is not armed.
func NewDeadline(opts Options) *Deadline {
	if opts.Reboot == nil {
		opts.Reboot = unix.Reboot
	}

	if opts.Sync == nil {
		opts.Sync = unix.Sync
	}

	if opts.SyncTimeout == 0 {
		opts.SyncTimeout = defaultSyncTimeout
	}

	if opts.ProgressInterval == 0 {
		opts.ProgressInterval = defaultProgressInterval
	}

	if opts.Logger == nil {
		opts.Logger = log.Default()
	}

	return &Deadline{
		opts:  opts,
		tasks: map[string]*runningTask{},
	}
}

var defaultDeadline = sync.OnceValue(func() *Deadline {
	return NewDeadline(Options{})
})

// Default returns the Deadline of the machined process.
func Default() *Deadline {
	return defaultDeadline()
}

// Arm starts the timer of the shutdown.
//
// If the deadline is already armed (the sequence was started again after it failed), the earlier
// expiry time is kept, so that retrying a stuck reboot does not postpone it.
func (d *Deadline) Arm(ctx context.Context, req ArmRequest) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.armed != nil {
		d.opts.Logger.Printf("shutdown deadline: already armed by the %s sequence, the node goes down at %s at the latest",
			d.armed.request.Sequence, d.armed.expires.Format(time.TimeOnly))

		return
	}

	now := time.Now()

	a := &armed{
		request: req,
		// keep the actor ID of the request, so that the events of the deadline reach `talosctl reboot --wait`
		ctx:     context.WithoutCancel(ctx),
		started: now,
		expires: now.Add(req.Timeout),
		stop:    make(chan struct{}),
	}

	a.timer = time.AfterFunc(req.Timeout, func() { d.fire(a) })
	d.armed = a

	if req.Events != nil {
		// Watch only registers the watcher, so that no event published after Arm returns is missed;
		// the events are delivered in the background
		d.follow(a)
	}

	go d.reportProgress(a)

	d.opts.Logger.Printf("shutdown deadline: the %s sequence has %s to stop the node, until %s; after that the node %s without finishing it",
		req.Sequence, req.Timeout, a.expires.Format(time.TimeOnly), describeCmd(req.Cmd))
}

// Disarm stops the timer, e.g. before an upgrade writes the new version to the disk.
func (d *Deadline) Disarm(reason string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.armed == nil {
		return
	}

	d.disarmLocked()

	d.opts.Logger.Printf("shutdown deadline: stopped, %s", reason)
}

// Stopped returns a channel which is closed while the deadline is not armed. When it is armed, the
// channel closes when it is disarmed, and never if the node goes down first.
func (d *Deadline) Stopped() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.armed != nil {
		return d.armed.stop
	}

	stopped := make(chan struct{})
	close(stopped)

	return stopped
}

func (d *Deadline) disarmLocked() {
	d.armed.timer.Stop()
	close(d.armed.stop)

	d.armed = nil
	d.phase = ""
	clear(d.tasks)
}

// SequenceFinished tells the deadline that a sequence has returned.
//
// A failed upgrade cancels the deadline, see ArmRequest.KeepRunningOnFailure. A failed reboot or
// shutdown keeps it: nothing else will take the node down.
func (d *Deadline) SequenceFinished(sequence string, err error) {
	if err == nil || runtime.IsRebootError(err) {
		return
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.armed == nil || d.armed.request.Sequence != sequence {
		return
	}

	if d.armed.request.KeepRunningOnFailure {
		d.disarmLocked()

		d.opts.Logger.Printf("shutdown deadline: stopped, the %s sequence failed and the node keeps running", sequence)

		return
	}

	d.opts.Logger.Printf("shutdown deadline: the %s sequence failed, the node %s when the deadline passes at %s",
		sequence, describeCmd(d.armed.request.Cmd), d.armed.expires.Format(time.TimeOnly))
}

// Observe updates the phase and the tasks the sequence is running from a runtime event.
func (d *Deadline) Observe(msg proto.Message) {
	d.observeAt(msg, time.Now())
}

func (d *Deadline) observeAt(msg proto.Message, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.armed == nil {
		return
	}

	switch event := msg.(type) {
	case *machineapi.PhaseEvent:
		if event.GetAction() == machineapi.PhaseEvent_START {
			d.phase = event.GetPhase()
			d.phaseStart = now
		}
	case *machineapi.TaskEvent:
		if event.GetTask() == DeadlineTask {
			return
		}

		task, running := d.tasks[event.GetTask()]

		switch {
		case event.GetMessage() != "":
			if running {
				task.waitingFor = event.GetMessage()
			}
		case event.GetAction() == machineapi.TaskEvent_START:
			d.tasks[event.GetTask()] = &runningTask{started: now}
		default:
			delete(d.tasks, event.GetTask())
		}
	}
}

// follow starts feeding the events of the sequence to Observe while the deadline is armed.
func (d *Deadline) follow(a *armed) {
	err := a.request.Events.Watch(func(events <-chan runtime.EventInfo) {
		for {
			select {
			case <-a.stop:
				return
			case event, ok := <-events:
				if !ok {
					return
				}

				d.Observe(event.Payload)
			}
		}
	})
	if err != nil {
		d.opts.Logger.Printf("shutdown deadline: failed to follow the sequence events, the report will not name the stuck task: %s", err)
	}
}

// reportProgress reports the step the node waits for until the deadline is disarmed or fires.
func (d *Deadline) reportProgress(a *armed) {
	ticker := time.NewTicker(d.opts.ProgressInterval)
	defer ticker.Stop()

	for {
		select {
		case <-a.stop:
			return
		case <-ticker.C:
		}

		d.mu.Lock()

		if d.armed != a || d.fired {
			d.mu.Unlock()

			return
		}

		now := time.Now()
		message := fmt.Sprintf("stopping for %s of %s: %s",
			now.Sub(a.started).Round(time.Second), a.request.Timeout, d.describeLocked(now))

		d.mu.Unlock()

		d.publish(a, message)
	}
}

// fire takes the node down when the timeout of the armed deadline passes.
func (d *Deadline) fire(a *armed) {
	d.mu.Lock()

	if d.armed != a || d.fired {
		d.mu.Unlock()

		return
	}

	d.fired = true

	message := fmt.Sprintf("the %s sequence did not stop the node within %s; still running: %s; the node %s now without finishing the sequence",
		a.request.Sequence, a.request.Timeout, d.describeLocked(time.Now()), describeCmd(a.request.Cmd))

	d.mu.Unlock()

	d.publish(a, message)
	d.syncWithTimeout()

	if err := d.opts.Reboot(a.request.Cmd); err != nil {
		d.opts.Logger.Printf("shutdown deadline: the node failed to %s: %s", describeCmdVerb(a.request.Cmd), err)
	}
}

func (d *Deadline) publish(a *armed, message string) {
	d.opts.Logger.Printf("shutdown deadline: %s", message)

	if a.request.Events != nil {
		a.request.Events.Publish(a.ctx, &machineapi.TaskEvent{
			Task:    DeadlineTask,
			Action:  machineapi.TaskEvent_START,
			Message: message,
		})
	}
}

// syncWithTimeout flushes the filesystems, giving up after SyncTimeout.
func (d *Deadline) syncWithTimeout() {
	done := make(chan struct{})

	go func() {
		d.opts.Sync()
		close(done)
	}()

	select {
	case <-done:
		d.opts.Logger.Print("shutdown deadline: filesystems synced")
	case <-time.After(d.opts.SyncTimeout):
		d.opts.Logger.Printf("shutdown deadline: syncing the filesystems did not finish within %s, a filesystem does not respond; going on without it", d.opts.SyncTimeout)
	}
}

// describeLocked describes the phase and the tasks which are running.
func (d *Deadline) describeLocked(now time.Time) string {
	if d.phase == "" {
		return "no phase has started yet"
	}

	var sb strings.Builder

	fmt.Fprintf(&sb, "phase %q for %s", d.phase, now.Sub(d.phaseStart).Round(time.Second))

	if len(d.tasks) == 0 {
		sb.WriteString(", no task is running")

		return sb.String()
	}

	names := make([]string, 0, len(d.tasks))
	for name := range d.tasks {
		names = append(names, name)
	}

	slices.Sort(names)

	for _, name := range names {
		task := d.tasks[name]

		fmt.Fprintf(&sb, ", task %q for %s", name, now.Sub(task.started).Round(time.Second))

		if task.waitingFor != "" {
			fmt.Fprintf(&sb, " (last step: %s)", task.waitingFor)
		}
	}

	return sb.String()
}

func describeCmd(cmd int) string {
	switch cmd {
	case unix.LINUX_REBOOT_CMD_POWER_OFF:
		return "powers off"
	case unix.LINUX_REBOOT_CMD_HALT:
		return "halts"
	default:
		return "reboots"
	}
}

func describeCmdVerb(cmd int) string {
	switch cmd {
	case unix.LINUX_REBOOT_CMD_POWER_OFF:
		return "power off"
	case unix.LINUX_REBOOT_CMD_HALT:
		return "halt"
	default:
		return "reboot"
	}
}
