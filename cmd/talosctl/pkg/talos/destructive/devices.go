// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package destructive

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
)

// BlockDevice is a disk or a partition of a node, as the wipe summary shows it.
type BlockDevice struct {
	// Name is the device name without /dev/, such as sda or sda5.
	Name string
	// Size is the size as the node reports it, such as "2.1 GB"; empty when unknown.
	Size string
	// Model is the disk model; partitions show the model of their disk.
	Model string
	// Volumes are the volumes that live on the device.
	Volumes []string
	// ReadOnly and CDROM mark devices the node refuses to wipe.
	ReadOnly bool
	CDROM    bool
}

// State says in a few words whether the node will let the device be wiped.
func (d BlockDevice) State() string {
	switch {
	case d.CDROM:
		return "CD-ROM, cannot be wiped"
	case d.ReadOnly:
		return "read-only, cannot be wiped"
	case len(d.Volumes) > 0:
		return "in use by volume " + strings.Join(d.Volumes, ", ")
	default:
		return "not used by any volume"
	}
}

// DevicesClient is the part of the node API the wipe summary reads.
//
// It is called with a context which already targets one node.
type DevicesClient interface {
	BlockDevices(ctx context.Context) ([]BlockDevice, error)
}

// DevicesTimeout bounds how long talosctl waits for the block devices of one node.
const DevicesTimeout = 15 * time.Second

// NodeDevices are the block devices of one node.
type NodeDevices struct {
	Node    string
	Devices []BlockDevice
}

// WipeTarget is one block device on one node that a wipe destroys.
type WipeTarget struct {
	Node   string
	Device BlockDevice
}

// ResolveWipeTargets finds every named device on every node.
//
// A wipe is only useful when it hits the device the operator meant, so a name
// that a node does not have is an error, in a dry run as well, and the error
// lists the devices the node does have.
func ResolveWipeTargets(names []string, nodes []NodeDevices) ([]WipeTarget, error) {
	var (
		targets []WipeTarget
		errs    []error
	)

	for _, node := range nodes {
		for _, name := range names {
			i := slices.IndexFunc(node.Devices, func(d BlockDevice) bool { return d.Name == name })
			if i < 0 {
				errs = append(errs, fmt.Errorf("block device %q not found on node %s; its block devices are: %s",
					safeout.Cell(name), safeout.Cell(node.Node), deviceNames(node.Devices)))

				continue
			}

			targets = append(targets, WipeTarget{Node: node.Node, Device: node.Devices[i]})
		}
	}

	if len(errs) > 0 {
		return nil, fmt.Errorf("%w\nnothing was changed", errors.Join(errs...))
	}

	return targets, nil
}

func deviceNames(devices []BlockDevice) string {
	if len(devices) == 0 {
		return "(none)"
	}

	names := make([]string, 0, len(devices))
	for _, d := range devices {
		names = append(names, safeout.Cell(d.Name))
	}

	slices.Sort(names)

	return strings.Join(names, ", ")
}
