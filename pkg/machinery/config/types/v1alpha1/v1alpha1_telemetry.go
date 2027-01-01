// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package v1alpha1

import (
	"fmt"
	"time"
)

const (
	// defaultTelemetryInterval is the default metrics export interval.
	defaultTelemetryInterval = 30 * time.Second
	// minTelemetryInterval is the minimum allowed metrics export interval.
	minTelemetryInterval = 5 * time.Second
)

// Validate checks telemetry configuration for errors.
func (tc *TelemetryConfig) Validate() error {
	if tc.TelemetryInterval != 0 && tc.TelemetryInterval < minTelemetryInterval {
		return fmt.Errorf("telemetry interval %s is below the minimum of %s", tc.TelemetryInterval, minTelemetryInterval)
	}

	return nil
}

// Endpoint implements config.Telemetry interface.
func (tc TelemetryConfig) Endpoint() string {
	return tc.TelemetryEndpoint
}

// Insecure implements config.Telemetry interface.
func (tc TelemetryConfig) Insecure() bool {
	return tc.TelemetryInsecure
}

// Interval implements config.Telemetry interface.
func (tc TelemetryConfig) Interval() time.Duration {
	if tc.TelemetryInterval == 0 {
		return defaultTelemetryInterval
	}

	return tc.TelemetryInterval
}

// ResourceAttributes implements config.Telemetry interface.
func (tc TelemetryConfig) ResourceAttributes() map[string]string {
	return tc.TelemetryResourceAttributes
}
