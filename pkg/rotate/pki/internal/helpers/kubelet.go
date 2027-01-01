// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package helpers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"

	"github.com/siderolabs/talos/pkg/machinery/client"
	v1alpha1res "github.com/siderolabs/talos/pkg/machinery/resources/v1alpha1"
)

const (
	// kubeletRestartTimeout is the time which the kubelet has to stop and to become healthy again.
	kubeletRestartTimeout = 5 * time.Minute

	describeKubeletTimeout = 10 * time.Second
)

var errKubeletRestartTimeout = errors.New("timeout")

// waitForKubeletRestart waits until the kubelet has stopped and has become healthy again.
//
// The kubelet does not always come back, for example if the node can't delete its old container.
func waitForKubeletRestart(ctx context.Context, watchCh <-chan safe.WrappedStateEvent[*v1alpha1res.Service], timeout time.Duration) error {
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, errKubeletRestartTimeout)
	defer cancel()

	stopped := false

	for {
		select {
		case ev := <-watchCh:
			healthy, err := isKubeletHealthy(ev)
			if err != nil {
				return err
			}

			if ev.Type() == state.Destroyed {
				stopped = true
			}

			if stopped && healthy {
				return nil
			}
		case <-ctx.Done():
			return kubeletRestartError(context.Cause(ctx), stopped, timeout)
		}
	}
}

func isKubeletHealthy(ev safe.WrappedStateEvent[*v1alpha1res.Service]) (bool, error) {
	switch ev.Type() {
	case state.Errored:
		// no more events come after this one
		return false, fmt.Errorf("error watching kubelet: %w", ev.Error())
	case state.Created, state.Updated:
		service, err := ev.Resource()
		if err != nil {
			return false, fmt.Errorf("error inspecting service: %w", err)
		}

		return service.TypedSpec().Running && service.TypedSpec().Healthy, nil
	case state.Destroyed, state.Bootstrapped, state.Noop:
	}

	return false, nil
}

func kubeletRestartError(cause error, stopped bool, timeout time.Duration) error {
	switch {
	case !errors.Is(cause, errKubeletRestartTimeout):
		return fmt.Errorf("interrupted while waiting for the kubelet to restart: %w", cause)
	case !stopped:
		return fmt.Errorf("kubelet has not restarted within %s", timeout)
	default:
		return fmt.Errorf("kubelet has stopped, but it is not healthy again after %s", timeout)
	}
}

// describeKubelet returns what the node says about its kubelet, or nothing if the node does not answer.
func describeKubelet(ctx context.Context, c *client.Client) string {
	ctx, cancel := context.WithTimeout(ctx, describeKubeletTimeout)
	defer cancel()

	services, err := c.ServiceInfo(ctx, "kubelet")
	if err != nil || len(services) == 0 {
		return ""
	}

	description := ", its state is " + services[0].Service.GetState()

	if events := services[0].Service.GetEvents().GetEvents(); len(events) > 0 {
		description += ": " + events[len(events)-1].GetMsg()
	}

	return description
}
