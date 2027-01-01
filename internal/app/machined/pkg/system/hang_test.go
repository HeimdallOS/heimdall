// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package system_test

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/events"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/health"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/process"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/restart"
)

// hangingService is a service whose health check fails with the error of check.
type hangingService struct {
	MockService

	check        health.Check
	restartAfter int
}

func (s *hangingService) HealthFunc(runtime.Runtime) health.Check {
	return s.check
}

func (s *hangingService) HealthSettings(runtime.Runtime) *health.Settings {
	return &health.Settings{
		Period:       10 * time.Millisecond,
		Timeout:      10 * time.Millisecond,
		RestartAfter: s.restartAfter,
	}
}

func noAnswer(ctx context.Context) error {
	<-ctx.Done()

	return ctx.Err()
}

func connectionRefused(context.Context) error {
	return &net.OpError{Op: "dial", Err: net.ErrClosed}
}

// TestHungService runs a process which stops itself with SIGSTOP. SIGTERM does not end such a process.
//
//nolint:tparallel // the first call of newRuntime sets an environment variable
func TestHungService(t *testing.T) {
	rt := newRuntime(t)

	for _, test := range []struct {
		name         string
		check        health.Check
		restartAfter int
		restarted    bool
	}{
		{name: "is restarted", check: noAnswer, restartAfter: 3, restarted: true},
		{name: "is left alone if its settings do not ask for it", check: noAnswer},
		{name: "is left alone if the check fails in another way", check: connectionRefused, restartAfter: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			svc := &hangingService{check: test.check, restartAfter: test.restartAfter}
			svc.name = "hanging"
			svc.runner = restart.New(
				process.NewRunner(
					false,
					&runner.Args{ID: "hanging", ProcessArgs: []string{"/bin/sh", "-c", "kill -STOP $$; sleep 3600"}},
					runner.WithLoggingManager(rt.Logging()),
					runner.WithGracefulShutdownTimeout(50*time.Millisecond),
				),
				restart.WithType(restart.Forever),
				restart.WithRestartInterval(time.Millisecond),
			)

			sr := system.NewServiceRunner(system.NewServices(rt), svc, rt)
			errCh := make(chan error, 1)

			go func() { errCh <- sr.Run() }()

			if test.restarted {
				require.EventuallyWithT(t, func(collect *assert.CollectT) {
					assert.GreaterOrEqual(collect, len(starts(sr)), 3)
				}, time.Minute, 10*time.Millisecond)

				assert.Contains(t, messages(sr), "3 health checks in a row got no answer")
				assert.Contains(t, messages(sr), "Sending SIGKILL")
			} else {
				time.Sleep(time.Second)

				assert.Len(t, starts(sr), 1)
			}

			sr.Shutdown()
			require.NoError(t, <-errCh)
		})
	}
}

// starts returns the messages about started processes.
func starts(sr *system.ServiceRunner) []string {
	var started []string

	for _, event := range sr.GetEventHistory(1000) {
		if event.State == events.StateRunning && strings.Contains(event.Message, "started with PID") {
			started = append(started, event.Message)
		}
	}

	return started
}

func messages(sr *system.ServiceRunner) string {
	var all strings.Builder

	for _, event := range sr.GetEventHistory(1000) {
		all.WriteString(event.Message + "\n")
	}

	return all.String()
}
