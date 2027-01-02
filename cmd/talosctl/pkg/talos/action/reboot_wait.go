// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package action

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mattn/go-isatty"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	"github.com/siderolabs/talos/pkg/cli"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
)

type rebootStatus struct {
	boot, phase string
	expires     time.Time
}

type rebootWait struct {
	prompting atomic.Bool
	mu        sync.Mutex
	active    map[string]rebootStatus
	output    io.Writer
	confirm   func(context.Context) bool
	force     func(context.Context, string, string) error
}

// RunReboot offers escalation only for a reboot requested from a terminal.
func (a *Tracker) RunReboot(ctx context.Context) error {
	if runtime.GOOS == "windows" || !a.isTerminal || !isatty.IsTerminal(os.Stdin.Fd()) {
		return a.Run(ctx)
	}
	// In plain mode report every event, including short phases between ticks.
	a.isTerminal = a.reporter.IsColorized()
	signals, release := cli.CaptureInterrupts(ctx)
	defer release()
	a.reboots = &rebootWait{active: map[string]rebootStatus{}, output: safeout.Stderr(), confirm: confirmForce, force: a.forceReboot}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.reboots.listen(ctx, signals, cancel, release)
	}()
	err := a.Run(ctx)
	cancel()
	<-done
	return err
}

func (w *rebootWait) start(node, boot string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.active[node] = rebootStatus{boot: boot, phase: "waiting for phase"}
}

func (w *rebootWait) finish(node string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.active, node)
}

func (w *rebootWait) observe(node string, event client.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.active[node]
	if !ok {
		return
	}
	switch msg := event.Payload.(type) {
	case *machineapi.PhaseEvent:
		if msg.GetAction() == machineapi.PhaseEvent_START {
			s.phase = msg.GetPhase()
		}
	case *machineapi.TaskEvent:
		if msg.GetTask() == "shutdownDeadline" {
			if left, valid := remaining(msg.GetMessage()); valid {
				s.expires = time.Now().Add(left)
			}
		}
	}
	w.active[node] = s
}

func remaining(message string) (time.Duration, bool) {
	fields := strings.Fields(message)
	if len(fields) < 5 || fields[0] != "stopping" || fields[1] != "for" || fields[3] != "of" {
		return 0, false
	}
	elapsed, elapsedErr := time.ParseDuration(fields[2])
	limit, limitErr := time.ParseDuration(strings.TrimSuffix(fields[4], ":"))
	if elapsedErr != nil || limitErr != nil || elapsed < 0 || limit <= 0 {
		return 0, false
	}
	return max(0, limit-elapsed), true
}

func (w *rebootWait) status() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var nodes []string
	for node, s := range w.active {
		left := "deadline not reported"
		if !s.expires.IsZero() {
			left = fmt.Sprintf("about %s left", max(0, time.Until(s.expires)).Round(time.Second))
		}
		fmt.Fprintf(w.output, "\n%s keeps rebooting. Last phase %s, %s.\n", safeout.Cell(node), safeout.Cell(s.phase), left)
		nodes = append(nodes, node)
	}
	slices.Sort(nodes)
	return nodes
}

func (w *rebootWait) listen(ctx context.Context, signals <-chan struct{}, cancel context.CancelFunc, release func()) {
	var shown bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-signals:
		}
		nodes := w.status()
		if len(nodes) == 0 {
			cancel()
			return
		}
		if !shown {
			fmt.Fprintln(w.output, "Press Ctrl+C again to offer a forced reboot.")
			shown = true
			continue
		}
		release()
		w.prompting.Store(true)
		fmt.Fprintf(w.output, "Force reboot %q and risk losing unsaved data? Type yes to confirm [no]: ", nodes)
		confirmed := w.confirm(ctx)
		w.prompting.Store(false)
		if !confirmed {
			fmt.Fprintln(w.output, "No forced reboot requested.")
			cancel()
			return
		}
		for _, node := range nodes {
			w.request(ctx, node)
		}
		return
	}
}

func (w *rebootWait) request(ctx context.Context, node string) {
	w.mu.Lock()
	s, ok := w.active[node]
	w.mu.Unlock()
	if !ok || ctx.Err() != nil {
		return
	}
	if err := w.force(ctx, node, s.boot); err != nil {
		fmt.Fprintf(w.output, "Could not force reboot %q: %s\n", node, safeout.Cell(err.Error()))
		return
	}
	fmt.Fprintf(w.output, "Requested forced reboot of %q.\n", node)
}

func (a *Tracker) forceReboot(ctx context.Context, node, boot string) error {
	const requestTimeout = 10 * time.Second
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	nodeCtx, c, err := a.clientExecutor.BuildClient(ctx, node)
	if err != nil {
		return fmt.Errorf("connecting to %q: %w", node, err)
	}
	current, err := getBootID(nodeCtx, c)
	if err != nil {
		return fmt.Errorf("checking boot ID: %w", err)
	}
	if boot == "" || boot == unauthorizedBootIDFallback || current != boot {
		return fmt.Errorf("original boot ID cannot be confirmed")
	}
	if err = c.Reboot(nodeCtx, client.WithRebootMode(machineapi.RebootRequest_FORCE)); err != nil {
		return fmt.Errorf("requesting forced reboot: %w", err)
	}
	return nil
}

func confirmForce(ctx context.Context) bool {
	// A separate descriptor lets cancellation interrupt the read without closing stdin.
	tty, err := os.OpenFile("/dev/tty", os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer tty.Close()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { tty.Close() })
	defer stop()

	return readConfirmation(ctx, tty)
}

func readConfirmation(ctx context.Context, tty io.Reader) bool {
	// Some systems cannot register a terminal with the Go poller. In
	// canonical mode a nonblocking read returns EAGAIN until Enter.
	var line [64]byte
	for {
		n, readErr := tty.Read(line[:])
		if !errors.Is(readErr, syscall.EAGAIN) {
			return readErr == nil && ctx.Err() == nil && string(line[:n]) == "yes\n"
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
}
