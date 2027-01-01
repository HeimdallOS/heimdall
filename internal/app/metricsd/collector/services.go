// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package collector

import (
	"context"
	"time"
)

// servicesTimeout is how long machined has to list the services.
const servicesTimeout = 2 * time.Second

// Service is a service of the node.
type Service struct {
	ID string
	// State is the state as `talosctl services` shows it.
	State string
	// Healthy is the result of the health check, nil if there is none.
	Healthy *bool
}

// ServiceLister lists the services of the node.
type ServiceLister func(ctx context.Context) ([]Service, error)

// unitStates are the states of a systemd unit.
var unitStates = []string{"activating", "active", "deactivating", "failed", "inactive"}

// unitState returns the systemd state for a state of machined.
func unitState(state string) string {
	switch state {
	case "Preparing", "Waiting", "Starting":
		return "activating"
	case "Running":
		return "active"
	case "Stopping":
		return "deactivating"
	case "Failed":
		return "failed"
	default: // Initialized, Finished, Skipped
		return "inactive"
	}
}

// collectServices reports the services the way node-exporter reports systemd units.
//
// There is no systemd on the node, but the dashboards and alerts for services use these metrics.
func (c *Collector) collectServices(e emitter) error {
	ctx, cancel := context.WithTimeout(context.Background(), servicesTimeout)
	defer cancel()

	services, err := c.services(ctx)
	if err != nil {
		return err
	}

	for _, service := range services {
		name := service.ID + ".service"
		current := unitState(service.State)

		for _, state := range unitStates {
			value := 0.0
			if state == current {
				value = 1
			}

			e.gauge("systemd_unit_state", "State of the service, in the terms of systemd.", value, "name", name, "state", state, "type", "simple")
		}

		if service.Healthy == nil {
			continue
		}

		healthy := 0.0
		if *service.Healthy {
			healthy = 1
		}

		// systemd has no health checks, so node-exporter has no metric for them
		emitter{ch: e.ch, namespace: "heimdall_"}.gauge("service_healthy", "Whether the health check of the service succeeds.", healthy, "name", name)
	}

	return nil
}
