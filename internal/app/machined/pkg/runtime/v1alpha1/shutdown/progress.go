// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package shutdown

import (
	"context"
	"fmt"
	"log"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

// Progress logs what a running task is doing and publishes it as a task event.
//
// The event carries the name of the task and the message, so that `talosctl reboot --wait` and
// `talosctl events` show it, and Deadline reports the last message of every running task as the
// thing the task waits for.
func Progress(ctx context.Context, events runtime.Publisher, logger *log.Logger, task, format string, args ...any) {
	message := fmt.Sprintf(format, args...)

	logger.Print(message)

	// A runtime without an event stream, such as the one in the sequencer task tests, only logs.
	if events == nil {
		return
	}

	events.Publish(ctx, &machineapi.TaskEvent{
		Task:    task,
		Action:  machineapi.TaskEvent_START,
		Message: message,
	})
}

// Printer returns a printf-like function which reports every message with Progress.
//
// It fits the printer argument of the unmount helpers, so that their fallbacks (forcing the unmount,
// detaching the mount) are published as task events.
func Printer(ctx context.Context, events runtime.Publisher, logger *log.Logger, task string) func(string, ...any) {
	return func(format string, args ...any) {
		Progress(ctx, events, logger, task, format, args...)
	}
}
