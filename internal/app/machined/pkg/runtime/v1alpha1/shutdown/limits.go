// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package shutdown

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	configruntime "github.com/siderolabs/talos/pkg/machinery/config/types/runtime"
)

// KubernetesAPIProbeTimeout is how long a step that needs the Kubernetes API waits for it to answer
// before the step is skipped.
const KubernetesAPIProbeTimeout = 10 * time.Second

// stepShare is the share of the shutdown timeout that a single step (draining the node, leaving etcd) may use.
const stepShare = 5

// ErrLimitExceeded is returned by RunWithLimit when a step does not finish within its limit.
var ErrLimitExceeded = errors.New("step did not finish within its time limit")

// Timeout returns the shutdown timeout set in the machine configuration, or the default one.
func Timeout(cfg config.Config) time.Duration {
	if cfg == nil {
		return configruntime.DefaultShutdownTimeout
	}

	if shutdownConfig := cfg.ShutdownConfig(); shutdownConfig != nil {
		return shutdownConfig.Timeout()
	}

	return configruntime.DefaultShutdownTimeout
}

// StepLimit returns the time limit of a single step for the given shutdown timeout.
//
// It is a fifth of the timeout (two minutes for the default of ten), so that one stuck step leaves
// enough time for the steps after it.
func StepLimit(timeout time.Duration) time.Duration {
	return timeout / stepShare
}

// RunWithLimit runs step and returns its error, or an error wrapping ErrLimitExceeded if step does not
// finish within limit.
//
// The context passed to step is canceled when the limit passes. A step that ignores the context
// (e.g. one blocked in a system call) is abandoned: it keeps running in the background, and its
// result is discarded.
func RunWithLimit(ctx context.Context, limit time.Duration, step func(ctx context.Context) error) error {
	stepCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	errCh := make(chan error, 1)

	go func() {
		errCh <- step(stepCtx)
	}()

	select {
	case err := <-errCh:
		if err != nil && errors.Is(stepCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return fmt.Errorf("%w (%s): %w", ErrLimitExceeded, limit, err)
		}

		return err
	case <-stepCtx.Done():
		if ctx.Err() != nil {
			return ctx.Err()
		}

		return fmt.Errorf("%w (%s)", ErrLimitExceeded, limit)
	}
}
