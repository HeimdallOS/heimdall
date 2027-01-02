// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package restart

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/siderolabs/talos/internal/app/machined/pkg/system/events"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner"
)

type restarter struct {
	wrappedRunner runner.Runner
	opts          *Options

	mu sync.Mutex
	// stopRun stops the current run, and is nil if there is none
	stopRun context.CancelCauseFunc
}

// New wraps runner.Runner with restart policy.
func New(wrapRunner runner.Runner, opts ...Option) runner.Runner {
	r := &restarter{
		wrappedRunner: wrapRunner,
		opts:          DefaultOptions(),
	}

	for _, opt := range opts {
		opt(r.opts)
	}

	return r
}

// Options is the functional options struct.
type Options struct {
	// Type describes the service's restart policy.
	Type Type
	// RestartInterval is the interval between restarts for failed runs.
	RestartInterval time.Duration
}

// Option is the functional option func.
type Option func(*Options)

// Type represents the service's restart policy.
type Type int

const (
	// Forever will always restart a process.
	Forever Type = iota
	// Once will run process exactly once.
	Once
	// UntilSuccess will restart process until run succeeds.
	UntilSuccess
)

func (t Type) String() string {
	switch t {
	case Forever:
		return "Forever"
	case Once:
		return "Once"
	case UntilSuccess:
		return "UntilSuccess"
	default:
		return "Unknown"
	}
}

// DefaultOptions describes the default options to a runner.
func DefaultOptions() *Options {
	return &Options{
		Type:            Forever,
		RestartInterval: 5 * time.Second,
	}
}

// WithType sets the type of a service.
func WithType(o Type) Option {
	return func(args *Options) {
		args.Type = o
	}
}

// WithRestartInterval sets the interval between restarts of the failed task.
func WithRestartInterval(interval time.Duration) Option {
	return func(args *Options) {
		args.RestartInterval = interval
	}
}

// Open implements the Runner interface.
func (r *restarter) Open() error {
	return r.wrappedRunner.Open()
}

// Run implements the Runner interface
//
//nolint:gocyclo
func (r *restarter) Run(ctx context.Context, eventSink events.Recorder, onStart runner.OnStart) (runner.Status, error) {
	var status runner.Status

	for {
		var err error

		// The wrapped runner returns of its own accord once ctx is done, so the stop is a plain
		// cancellation rather than a separate signal to deliver.
		status, err = r.runOnce(ctx, eventSink, onStart)

		if ctx.Err() != nil {
			return status, err
		}

		switch r.opts.Type {
		case Once:
			return status, err
		case UntilSuccess:
			if err == nil {
				return status, nil
			}

			eventSink(events.StateWaiting, "Error running %s, going to restart until it succeeds: %v", r.wrappedRunner, err)
		case Forever:
			if err == nil {
				eventSink(events.StateWaiting, "Runner %s exited without error, going to restart it", r.wrappedRunner)
			} else {
				eventSink(events.StateWaiting, "Error running %v, going to restart forever: %v", r.wrappedRunner, err)
			}
		}

		select {
		case <-ctx.Done():
			eventSink(events.StateStopping, "Aborting restart sequence")

			return status, nil
		case <-time.After(r.opts.RestartInterval):
		}
	}
}

// runOnce runs the wrapped runner until it ends or [restarter.Restart] stops it.
func (r *restarter) runOnce(ctx context.Context, eventSink events.Recorder, onStart runner.OnStart) (runner.Status, error) {
	runCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)

	r.setStopRun(stop)
	defer r.setStopRun(nil)

	status, err := r.wrappedRunner.Run(runCtx, eventSink, onStart)

	if ctx.Err() != nil || runCtx.Err() == nil {
		return status, err
	}

	// the run was stopped for a restart, so the wrapped runner does not report why
	if err != nil {
		return status, fmt.Errorf("%w (stopping it: %w)", context.Cause(runCtx), err)
	}

	return status, context.Cause(runCtx)
}

func (r *restarter) setStopRun(stop context.CancelCauseFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.stopRun = stop
}

// Restart implements the runner.Restarter interface.
func (r *restarter) Restart(reason error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.stopRun != nil {
		r.stopRun(reason)
	}
}

// Close implements the Runner interface.
func (r *restarter) Close() error {
	return r.wrappedRunner.Close()
}

// String implements the Runner interface.
func (r *restarter) String() string {
	return fmt.Sprintf("Restart(%s, %s)", r.opts.Type, r.wrappedRunner)
}
