// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package restart_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/app/machined/pkg/system/events"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/restart"
)

// stoppableRunner runs until it is stopped, and reports each start.
type stoppableRunner struct {
	started chan struct{}
	stopErr error
}

func (*stoppableRunner) Open() error    { return nil }
func (*stoppableRunner) Close() error   { return nil }
func (*stoppableRunner) String() string { return "stoppableRunner()" }

func (r *stoppableRunner) Run(ctx context.Context, _ events.Recorder, _ runner.OnStart) (runner.Status, error) {
	r.started <- struct{}{}

	<-ctx.Done()

	return runner.Status{Started: true}, r.stopErr
}

func TestRestart(t *testing.T) {
	t.Parallel()

	reason := errors.New("it hangs")
	stopErr := errors.New("it does not stop")

	run := func(t *testing.T, kind restart.Type, wrapped *stoppableRunner) (runner.Restarter, context.CancelFunc, <-chan error) {
		t.Helper()

		r := restart.New(wrapped, restart.WithType(kind), restart.WithRestartInterval(time.Millisecond))

		restarter, ok := r.(runner.Restarter)
		require.True(t, ok)

		restarter.Restart(reason) // does nothing before the start

		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)

		errCh := make(chan error, 1)

		go func() {
			_, err := r.Run(ctx, MockEventSink, nil)

			errCh <- err
		}()

		return restarter, cancel, errCh
	}

	t.Run("starts the runner again", func(t *testing.T) {
		t.Parallel()

		for _, kind := range []restart.Type{restart.Forever, restart.UntilSuccess} {
			wrapped := &stoppableRunner{started: make(chan struct{})}
			restarter, stop, errCh := run(t, kind, wrapped)

			<-wrapped.started

			for range 3 {
				restarter.Restart(reason)

				<-wrapped.started
			}

			stop()

			assert.NoError(t, <-errCh)
		}
	})

	t.Run("fails a runner which runs only once", func(t *testing.T) {
		t.Parallel()

		wrapped := &stoppableRunner{started: make(chan struct{}), stopErr: stopErr}
		restarter, _, errCh := run(t, restart.Once, wrapped)

		<-wrapped.started

		restarter.Restart(reason)

		err := <-errCh

		assert.ErrorIs(t, err, reason)
		assert.ErrorIs(t, err, stopErr)
	})
}
