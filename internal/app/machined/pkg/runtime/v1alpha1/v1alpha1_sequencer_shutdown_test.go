// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//nolint:testpackage
package v1alpha1

import (
	"log"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime/logging"
	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime/v1alpha1/platform/metal"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

func phaseNames(phases []runtime.Phase) []string {
	names := make([]string, 0, len(phases))
	for _, phase := range phases {
		names = append(names, phase.Name)
	}

	return names
}

func TestShutdownDeadlinePhases(t *testing.T) {
	t.Setenv("PLATFORM", "container")

	state, err := NewState()
	require.NoError(t, err)

	metalPlatform := &metal.Metal{}
	state.platform = metalPlatform
	state.machine.platform = metalPlatform

	rt := NewRuntime(
		state,
		NewEvents(1000, 10),
		logging.NewCircularBufferLoggingManager(log.New(t.Output(), "fallback logger: ", log.Flags())),
	)
	sequencer := NewSequencer()

	t.Run("reboot and shutdown arm the deadline before stopping anything", func(t *testing.T) {
		for _, phases := range [][]runtime.Phase{
			sequencer.Reboot(rt, &machineapi.RebootRequest{}),
			sequencer.Shutdown(rt, &machineapi.ShutdownRequest{}),
		} {
			names := phaseNames(phases)

			assert.Equal(t, "shutdownDeadline", names[0], names)
			assert.NotContains(t, names, "stopShutdownDeadline")
		}
	})

	t.Run("forced reboot has nothing to bound", func(t *testing.T) {
		names := phaseNames(sequencer.Reboot(rt, &machineapi.RebootRequest{Mode: machineapi.RebootRequest_FORCE}))

		assert.Equal(t, []string{"reboot"}, names)
	})

	t.Run("upgrade is not interrupted while it writes the new version", func(t *testing.T) {
		names := phaseNames(sequencer.Upgrade(rt, &machineapi.UpgradeRequest{}))

		assert.Equal(t, "shutdownDeadline", names[0], names)

		upgrade := slices.Index(names, "upgrade")
		require.NotEqual(t, -1, upgrade)

		assert.Equal(t, "stopShutdownDeadline", names[upgrade-1])
		assert.Equal(t, "shutdownDeadline", names[upgrade+1])
	})
}

func TestIsNetworkOrBlockVolume(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		device, fstype string
		expected       bool
	}{
		{"10.5.0.1:/export", "nfs4", true},
		{"10.5.0.1:6789:/volumes/csi", "ceph", true},
		{"/dev/rbd0", "ext4", true},
		{"ceph-fuse", "fuse.ceph-fuse", true},
		{"tmpfs", "tmpfs", false},
		{"overlay", "overlay", false},
		{"shm", "tmpfs", false},
	} {
		assert.Equal(t, test.expected, isNetworkOrBlockVolume(test.device, test.fstype), "%s %s", test.device, test.fstype)
	}
}
