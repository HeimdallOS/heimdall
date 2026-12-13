// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build !heimdall_no_hypervisor

package registry

// hypervisorEnabled retains upstream library tests; distribution builds disable
// these document kinds and keep the services and controllers unregistered.
const hypervisorEnabled = true
