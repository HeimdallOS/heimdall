// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package config

import "net/netip"

// NodeMetricsConfig defines the interface to access the settings of the operating system metrics.
type NodeMetricsConfig interface {
	NodeMetricsConfigSignal()

	// ListenAddresses are the addresses and ports on which the node serves the metrics.
	ListenAddresses() []netip.AddrPort
	// AllowedSubnets are the subnets that may connect.
	AllowedSubnets() []netip.Prefix
}
