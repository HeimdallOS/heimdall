// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package registry_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/internal/registry"
)

func TestRemovedKinds(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{
		"ContentLibraryConfig",
		"StoragePoolConfig",
		"VirtualMachineConfig",
		"VirtualMachineProfileConfig",
	} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			_, err := registry.NewRegistry().New(kind, "v1alpha1")
			require.Error(t, err)

			assert.ErrorIs(t, err, registry.ErrRemoved)
			assert.NotErrorIs(t, err, registry.ErrNotRegistered)
			assert.EqualError(t, err, kind+" is not supported by HeimdallOS: the Talos hypervisor feature was removed; see "+registry.RoadmapURL)
		})
	}
}

func TestUnknownKindIsNotRemoved(t *testing.T) {
	t.Parallel()

	_, err := registry.NewRegistry().New("NoSuchConfig", "v1alpha1")
	require.Error(t, err)

	assert.ErrorIs(t, err, registry.ErrNotRegistered)
	assert.NotErrorIs(t, err, registry.ErrRemoved)
	assert.EqualError(t, err, `"NoSuchConfig" "v1alpha1": not registered`)
}
