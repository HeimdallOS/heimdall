// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package configloader

import "github.com/siderolabs/talos/pkg/machinery/config/internal/registry"

// RegisteredKinds returns a sorted snapshot of the document kinds available to
// this build. Tools inspecting source must not treat dormant definitions as
// configuration the distribution accepts.
func RegisteredKinds() []string {
	return registry.Kinds()
}
