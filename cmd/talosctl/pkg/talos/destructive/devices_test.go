// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package destructive_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/destructive"
)

var workerDevices = destructive.NodeDevices{
	Node: "10.5.0.5",
	Devices: []destructive.BlockDevice{
		{Name: "vda", Size: "11 GB", Model: "QEMU HARDDISK", Volumes: []string{"EPHEMERAL", "META", "STATE"}},
		{Name: "vda6", Size: "1.0 GB", Model: "QEMU HARDDISK", Volumes: []string{"STATE"}},
		{Name: "sda", Size: "2.1 GB", Model: "QEMU HARDDISK"},
		{Name: "sr0", Model: "QEMU DVD-ROM", CDROM: true},
	},
}

func TestResolveWipeTargets(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		names   []string
		nodes   []destructive.NodeDevices
		want    []string
		wantErr string
	}{
		{
			name:  "finds a disk the node has",
			names: []string{"sda"},
			nodes: []destructive.NodeDevices{workerDevices},
			want:  []string{"10.5.0.5/sda"},
		},
		{
			name:  "refuses a device the node does not have and lists the ones it has",
			names: []string{"vdb"},
			nodes: []destructive.NodeDevices{workerDevices},
			wantErr: `block device "vdb" not found on node 10.5.0.5; its block devices are: sda, sr0, vda, vda6
nothing was changed`,
		},
		{
			name:  "refuses when one of several nodes lacks the device",
			names: []string{"sda"},
			nodes: []destructive.NodeDevices{
				workerDevices,
				{Node: "10.5.0.6", Devices: []destructive.BlockDevice{{Name: "vda"}}},
			},
			wantErr: `block device "sda" not found on node 10.5.0.6; its block devices are: vda
nothing was changed`,
		},
		{
			name:  "says so when a node reports no devices",
			names: []string{"sda"},
			nodes: []destructive.NodeDevices{{Node: "10.5.0.7"}},
			wantErr: `block device "sda" not found on node 10.5.0.7; its block devices are: (none)
nothing was changed`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			targets, err := destructive.ResolveWipeTargets(tc.names, tc.nodes)
			if tc.wantErr != "" {
				assert.EqualError(t, err, tc.wantErr)

				return
			}

			require.NoError(t, err)

			var got []string
			for _, target := range targets {
				got = append(got, target.Node+"/"+target.Device.Name)
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestBlockDeviceStateSaysWhetherTheNodeWillWipeIt(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "not used by any volume", destructive.BlockDevice{Name: "sda"}.State())
	assert.Equal(t, "in use by volume EPHEMERAL, META", destructive.BlockDevice{Volumes: []string{"EPHEMERAL", "META"}}.State())
	assert.Equal(t, "read-only, cannot be wiped", destructive.BlockDevice{ReadOnly: true}.State())
	assert.Equal(t, "CD-ROM, cannot be wiped", destructive.BlockDevice{CDROM: true}.State())
}

func TestWipeSummaryListsTheDevices(t *testing.T) {
	t.Parallel()

	targets, err := destructive.ResolveWipeTargets([]string{"sda"}, []destructive.NodeDevices{workerDevices})
	require.NoError(t, err)

	plan := diskPlan([]string{"sda"}, []string{"10.5.0.5"})
	plan.Devices = targets

	assert.Equal(t, `You are about to WIPE 1 block device on 1 node:

  node      10.5.0.5
  target    sda  (wipe method FAST)

  NODE      DEVICE  SIZE    MODEL          STATE
  10.5.0.5  sda     2.1 GB  QEMU HARDDISK  not used by any volume

All data on the listed devices is lost. This cannot be undone.
`, plan.Render())
}
