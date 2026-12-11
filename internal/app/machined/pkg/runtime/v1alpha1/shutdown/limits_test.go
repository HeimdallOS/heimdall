// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package shutdown_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime/v1alpha1/shutdown"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	configruntime "github.com/siderolabs/talos/pkg/machinery/config/types/runtime"
)

func TestTimeout(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 10*time.Minute, shutdown.Timeout(nil))

	empty, err := container.New()
	require.NoError(t, err)

	assert.Equal(t, 10*time.Minute, shutdown.Timeout(empty))

	doc := configruntime.NewShutdownConfigV1Alpha1()
	doc.ShutdownTimeout = 20 * time.Minute

	withDoc, err := container.New(doc)
	require.NoError(t, err)

	assert.Equal(t, 20*time.Minute, shutdown.Timeout(withDoc))
	assert.Equal(t, 4*time.Minute, shutdown.StepLimit(shutdown.Timeout(withDoc)))
	assert.Equal(t, 2*time.Minute, shutdown.StepLimit(shutdown.Timeout(nil)))
}

func TestRunWithLimit(t *testing.T) {
	t.Parallel()

	t.Run("step finishes", func(t *testing.T) {
		t.Parallel()

		failure := errors.New("eviction blocked by a PodDisruptionBudget")

		require.NoError(t, shutdown.RunWithLimit(t.Context(), time.Second, func(context.Context) error { return nil }))
		require.ErrorIs(t, shutdown.RunWithLimit(t.Context(), time.Second, func(context.Context) error { return failure }), failure)
	})

	t.Run("step honors the context", func(t *testing.T) {
		t.Parallel()

		err := shutdown.RunWithLimit(t.Context(), 50*time.Millisecond, func(ctx context.Context) error {
			<-ctx.Done()

			return ctx.Err()
		})

		require.ErrorIs(t, err, shutdown.ErrLimitExceeded)
		assert.Contains(t, err.Error(), "step did not finish within its time limit (50ms)")
	})

	t.Run("step ignores the context", func(t *testing.T) {
		t.Parallel()

		blocked := make(chan struct{})
		t.Cleanup(func() { close(blocked) })

		start := time.Now()

		err := shutdown.RunWithLimit(t.Context(), 50*time.Millisecond, func(context.Context) error {
			<-blocked

			return nil
		})

		require.ErrorIs(t, err, shutdown.ErrLimitExceeded)
		assert.Less(t, time.Since(start), 5*time.Second)
	})

	t.Run("caller cancels", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		err := shutdown.RunWithLimit(ctx, time.Hour, func(ctx context.Context) error {
			<-ctx.Done()

			return ctx.Err()
		})

		require.ErrorIs(t, err, context.Canceled)
		require.NotErrorIs(t, err, shutdown.ErrLimitExceeded)
	})
}
