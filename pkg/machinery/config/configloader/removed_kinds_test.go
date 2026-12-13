// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build heimdall_no_hypervisor

package configloader_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
)

// TestRemovedHypervisorKinds checks that a machine configuration with a document of the removed
// Talos hypervisor is rejected with an error that names the kind, rather than accepted with the
// document ignored.
func TestRemovedHypervisorKinds(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		kind     string
		document string
	}{
		{
			kind: "VirtualMachineConfig",
			document: `apiVersion: v1alpha1
kind: VirtualMachineConfig
name: vm1
powerState: running
cpu:
  count: 1
memory:
  size: 512MiB
`,
		},
		{
			kind: "VirtualMachineProfileConfig",
			document: `apiVersion: v1alpha1
kind: VirtualMachineProfileConfig
name: profile1
`,
		},
		{
			kind: "ContentLibraryConfig",
			document: `apiVersion: v1alpha1
kind: ContentLibraryConfig
name: images
backing:
  volume: vm-images
`,
		},
		{
			kind: "StoragePoolConfig",
			document: `apiVersion: v1alpha1
kind: StoragePoolConfig
name: pool1
volume:
  name: vm-data
`,
		},
	} {
		t.Run(test.kind, func(t *testing.T) {
			t.Parallel()
			require.NotContains(t, configloader.RegisteredKinds(), test.kind)

			// The removed document follows a supported one, so the error must come from the
			// removed kind, not from an empty or malformed configuration.
			source := []byte(`apiVersion: v1alpha1
kind: HostnameConfig
hostname: node1
---
` + test.document)

			_, err := configloader.NewFromBytes(source)
			require.Error(t, err)
			require.ErrorContains(t, err, test.kind+
				" is not supported by HeimdallOS: the Talos hypervisor feature was removed;"+
				" see https://github.com/HeimdallOS/heimdall/blob/main/ROADMAP.md")
		})
	}
}
