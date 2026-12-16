// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package config

import "time"

// ShutdownConfig defines the interface to access the limits of the reboot, shutdown and upgrade sequences.
type ShutdownConfig interface {
	ShutdownConfigSignal()

	// Timeout is the longest time the node spends stopping before it reboots or powers off.
	Timeout() time.Duration
}
