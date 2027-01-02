// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package internal_test

import (
	"testing"

	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	storaged "github.com/siderolabs/talos/internal/app/storaged"
	"github.com/siderolabs/talos/pkg/grpc/middleware/authz"
	"github.com/siderolabs/talos/pkg/machinery/api/storage"
	"github.com/siderolabs/talos/pkg/machinery/resources/block"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

func TestCheckWipeAllowed(t *testing.T) {
	t.Parallel()

	admin := role.MakeSet(role.Admin)
	reader := role.MakeSet(role.Reader)
	nodeAPI := role.MakeSet(role.NodeAPI, role.Reader) // the roles of the nodeapi service

	unused := []*storage.BlockDeviceWipeDescriptor{{Device: "vdb"}, {Device: "vdc"}}
	skipVolumes := []*storage.BlockDeviceWipeDescriptor{{Device: "vdb"}, {Device: "vdc", SkipVolumeCheck: true}}
	skipSecondaries := []*storage.BlockDeviceWipeDescriptor{{Device: "vdb"}, {Device: "vdc", SkipSecondaryCheck: true}}

	for name, test := range map[string]struct {
		roles         role.Set
		inMaintenance bool
		devices       []*storage.BlockDeviceWipeDescriptor
		refused       bool
	}{
		"admin":                               {roles: admin, devices: unused},
		"admin without the volume check":      {roles: admin, devices: skipVolumes},
		"reader":                              {roles: reader, devices: unused, refused: true},
		"reader in maintenance":               {roles: reader, inMaintenance: true, devices: skipVolumes},
		"nodeapi":                             {roles: nodeAPI, devices: unused},
		"nodeapi without the volume check":    {roles: nodeAPI, devices: skipVolumes, refused: true},
		"nodeapi without the secondary check": {roles: nodeAPI, devices: skipSecondaries, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := storaged.CheckWipeAllowed(test.roles, test.inMaintenance, test.devices)
			if test.refused {
				assert.ErrorIs(t, err, authz.ErrNotAuthorized)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestGetSystemDiskPathsForListing(t *testing.T) {
	for _, test := range []struct {
		name        string
		secondaries []string
		createVDA   bool
		expected    []string
	}{
		{
			name:        "complete topology",
			secondaries: []string{"vda"},
			createVDA:   true,
			expected: []string{
				"/dev/disk/by-id/md-name-talos:boot",
				"/dev/md127",
				"/dev/vda",
			},
		},
		{
			name:        "incomplete topology falls back to direct system disk",
			secondaries: []string{"vda"},
			expected: []string{
				"/dev/disk/by-id/md-name-talos:boot",
				"/dev/md127",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			st := state.WrapCore(inmem.NewState())

			systemDisk := block.NewSystemDisk(block.NamespaceName, block.SystemDiskID)
			systemDisk.TypedSpec().DiskID = "md127"
			systemDisk.TypedSpec().DevPath = "/dev/disk/by-id/md-name-talos:boot"
			require.NoError(t, st.Create(ctx, systemDisk))

			md := block.NewDevice(block.NamespaceName, "md127")
			md.TypedSpec().Secondaries = test.secondaries
			require.NoError(t, st.Create(ctx, md))

			if test.createVDA {
				require.NoError(t, st.Create(ctx, block.NewDevice(block.NamespaceName, "vda")))
			}

			paths, err := storaged.GetSystemDiskPathsForListing(ctx, st)
			require.NoError(t, err)
			assert.ElementsMatch(t, test.expected, paths)
		})
	}
}
