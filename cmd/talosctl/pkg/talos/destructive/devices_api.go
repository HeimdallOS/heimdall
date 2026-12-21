// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package destructive

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/cosi-project/runtime/pkg/safe"

	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/resources/block"
)

// APIDevicesClient reads the block devices of a node through the node API.
//
// It reads the same resources the node checks before a wipe: the devices,
// the disks they belong to and the volumes that use them.
type APIDevicesClient struct {
	Client *client.Client
}

// BlockDevices implements DevicesClient.
func (a APIDevicesClient) BlockDevices(ctx context.Context) ([]BlockDevice, error) {
	disks, err := a.disks(ctx)
	if err != nil {
		return nil, err
	}

	sizes, err := a.volumeSizes(ctx)
	if err != nil {
		return nil, err
	}

	volumes, err := a.volumesByDevice(ctx)
	if err != nil {
		return nil, err
	}

	devices, err := safe.StateListAll[*block.Device](ctx, a.Client.State())
	if err != nil {
		return nil, fmt.Errorf("listing %s resources: %w", block.DeviceType, err)
	}

	var result []BlockDevice

	for device := range devices.All() {
		spec := device.TypedSpec()

		diskName := device.Metadata().ID()

		switch spec.Type {
		case block.DeviceTypeDisk:
		case block.DeviceTypePartition:
			diskName = spec.Parent
		default:
			// the node refuses to wipe loop devices, device mapper targets and the like
			continue
		}

		disk := disks[diskName]

		result = append(result, BlockDevice{
			Name:     device.Metadata().ID(),
			Size:     sizes[device.Metadata().ID()],
			Model:    disk.Model,
			Volumes:  volumes[device.Metadata().ID()],
			ReadOnly: disk.Readonly,
			CDROM:    disk.CDROM,
		})
	}

	return result, nil
}

func (a APIDevicesClient) disks(ctx context.Context) (map[string]block.DiskSpec, error) {
	items, err := safe.StateListAll[*block.Disk](ctx, a.Client.State())
	if err != nil {
		return nil, fmt.Errorf("listing %s resources: %w", block.DiskType, err)
	}

	disks := map[string]block.DiskSpec{}

	for disk := range items.All() {
		disks[disk.Metadata().ID()] = *disk.TypedSpec()
	}

	return disks, nil
}

// volumeSizes returns the size of every disk and partition the node has probed.
func (a APIDevicesClient) volumeSizes(ctx context.Context) (map[string]string, error) {
	items, err := safe.StateListAll[*block.DiscoveredVolume](ctx, a.Client.State())
	if err != nil {
		return nil, fmt.Errorf("listing %s resources: %w", block.DiscoveredVolumeType, err)
	}

	sizes := map[string]string{}

	for volume := range items.All() {
		sizes[volume.Metadata().ID()] = volume.TypedSpec().PrettySize
	}

	return sizes, nil
}

// volumesByDevice maps a device name to the volumes on it, matching devices the
// way the node does when it refuses to wipe a device in use.
func (a APIDevicesClient) volumesByDevice(ctx context.Context) (map[string][]string, error) {
	items, err := safe.StateListAll[*block.VolumeStatus](ctx, a.Client.State())
	if err != nil {
		return nil, fmt.Errorf("listing %s resources: %w", block.VolumeStatusType, err)
	}

	volumes := map[string][]string{}

	for status := range items.All() {
		for _, location := range []string{status.TypedSpec().Location, status.TypedSpec().MountLocation} {
			if location == "" {
				continue
			}

			name := filepath.Base(location)
			if !slices.Contains(volumes[name], status.Metadata().ID()) {
				volumes[name] = append(volumes[name], status.Metadata().ID())
			}
		}
	}

	return volumes, nil
}
