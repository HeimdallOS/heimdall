// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package action

import (
	"context"
	"fmt"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/siderolabs/go-retry/retry"

	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/resources/runtime"
)

const (
	// readyChecks is how many checks in a row the node must pass before
	// talosctl reports it back. One answer is not enough: early in the boot
	// the node API answers and then restarts while the node finishes starting,
	// so a command run right after talosctl returned failed with "connection
	// refused" (HeimdallOS/heimdall#70).
	readyChecks = 3
	// readyCheckInterval is the pause between two of those checks.
	readyCheckInterval = 2 * time.Second
)

// RebootedAndReadyPostCheckFn is a post check function that returns nil once the
// node has booted again, reports itself ready, and has answered its API
// several times in a row, so that the next command sent to it works.
func RebootedAndReadyPostCheckFn(ctx context.Context, c *client.Client, _, preActionBootID string) error {
	return checkRebootedAndReady(ctx, apiProbe{c: c}, preActionBootID, readyCheckInterval)
}

// nodeProbe reads what the readiness check needs from one node.
type nodeProbe interface {
	BootID(ctx context.Context) (string, error)
	// Ready is true when the node has finished booting and all its services are up.
	Ready(ctx context.Context) (bool, error)
}

// checkRebootedAndReady runs the probe readyChecks times, interval apart.
//
// It returns a retryable error as soon as one check fails, so the tracker
// starts the whole series again: the node has to pass all checks in a row.
func checkRebootedAndReady(ctx context.Context, probe nodeProbe, preActionBootID string, interval time.Duration) error {
	for i := range readyChecks {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(interval):
			}
		}

		if err := checkOnce(ctx, probe, preActionBootID); err != nil {
			return err
		}
	}

	return nil
}

func checkOnce(ctx context.Context, probe nodeProbe, preActionBootID string) error {
	// a client without the permission to read the boot ID cannot tell whether
	// the node rebooted; it still waits for the node to be ready
	if preActionBootID != unauthorizedBootIDFallback {
		bootID, err := probe.BootID(ctx)
		if err != nil {
			return retry.ExpectedErrorf("reading the boot ID: %w", err)
		}

		if bootID == preActionBootID {
			return retry.ExpectedErrorf("didn't reboot yet")
		}
	}

	ready, err := probe.Ready(ctx)
	if err != nil {
		return retry.ExpectedErrorf("reading the machine status: %w", err)
	}

	if !ready {
		return retry.ExpectedErrorf("the node is not ready yet")
	}

	return nil
}

// apiProbe reads the probe values through the node API.
type apiProbe struct {
	c *client.Client
}

// BootID implements nodeProbe.
func (p apiProbe) BootID(ctx context.Context) (string, error) {
	return getBootID(ctx, p.c)
}

// Ready implements nodeProbe.
func (p apiProbe) Ready(ctx context.Context) (bool, error) {
	status, err := safe.StateGetByID[*runtime.MachineStatus](ctx, p.c.State(), runtime.MachineStatusID)
	if err != nil {
		return false, fmt.Errorf("reading %s: %w", runtime.MachineStatusType, err)
	}

	return status.TypedSpec().Stage == runtime.MachineStageRunning && status.TypedSpec().Status.Ready, nil
}
