// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package registry

import (
	"errors"
	"fmt"
)

// ErrRemoved indicates that the document kind existed in Talos but was removed from HeimdallOS.
var ErrRemoved = errors.New("not supported by HeimdallOS")

// RoadmapURL points to the document that describes what HeimdallOS plans instead of a removed feature.
const RoadmapURL = "https://github.com/HeimdallOS/heimdall/blob/main/ROADMAP.md"

// hypervisorRemovedReason explains why the documents of the Talos hypervisor are rejected.
const hypervisorRemovedReason = "the Talos hypervisor feature was removed"

// removedKinds maps a removed document kind to the reason it was removed.
//
// A machine configuration that still contains one of these kinds is rejected rather than
// accepted with the document ignored, so that a node never runs without workloads its
// operator declared.
var removedKinds = map[string]string{
	"ContentLibraryConfig":        hypervisorRemovedReason,
	"StoragePoolConfig":           hypervisorRemovedReason,
	"VirtualMachineConfig":        hypervisorRemovedReason,
	"VirtualMachineProfileConfig": hypervisorRemovedReason,
}

// RemovedError reports a document kind that HeimdallOS no longer supports.
type RemovedError struct {
	Kind   string
	Reason string
}

// Error implements error.
func (e *RemovedError) Error() string {
	return fmt.Sprintf("%s is %s: %s; see %s", e.Kind, ErrRemoved, e.Reason, RoadmapURL)
}

// Unwrap allows errors.Is(err, ErrRemoved).
func (e *RemovedError) Unwrap() error {
	return ErrRemoved
}

// checkRemoved returns a RemovedError if the kind was removed from HeimdallOS.
func checkRemoved(kind string) error {
	if reason, ok := removedKinds[kind]; ok {
		return &RemovedError{Kind: kind, Reason: reason}
	}

	return nil
}
