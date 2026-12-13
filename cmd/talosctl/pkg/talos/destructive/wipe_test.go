// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package destructive_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/destructive"
)

func diskPlan(targets []string, nodes []string) destructive.WipePlan {
	return destructive.WipePlan{
		Kind:        "block device",
		KindPlural:  "block devices",
		Targets:     targets,
		Nodes:       nodes,
		Detail:      "wipe method FAST",
		Consequence: "All data on the listed devices is lost.",
	}
}

func TestWipeSingleDevice(t *testing.T) {
	t.Parallel()

	plan := diskPlan([]string{"sda5"}, []string{"10.5.0.2"})

	assert.Equal(t, `You are about to WIPE 1 block device on 1 node:

  node      10.5.0.2
  target    sda5  (wipe method FAST)

All data on the listed devices is lost. This cannot be undone.
`, plan.Render())

	prompt := plan.Prompt()
	assert.Equal(t, "sda5", prompt.Expected)
	assert.Equal(t, "the name of the block device (sda5)", prompt.Request)
}

func TestWipeSeveralDevicesOnSeveralNodes(t *testing.T) {
	t.Parallel()

	plan := diskPlan([]string{"vdb", "vdc"}, []string{"10.5.0.2", "10.5.0.3", "10.5.0.4"})

	assert.Equal(t, `You are about to WIPE 2 block devices on each of 3 nodes:

  nodes     10.5.0.2, 10.5.0.3, 10.5.0.4
  targets   vdb, vdc  (wipe method FAST)

All data on the listed devices is lost. This cannot be undone.
`, plan.Render())

	prompt := plan.Prompt()
	assert.Equal(t, "wipe 6 block devices", prompt.Expected)
	assert.Equal(t, `"wipe 6 block devices"`, prompt.Request)
}

func TestWipeOneVolumeGroupOnTwoNodes(t *testing.T) {
	t.Parallel()

	plan := destructive.WipePlan{
		Kind:       "LVM volume group",
		KindPlural: "LVM volume groups",
		Targets:    []string{"vg0"},
		Nodes:      []string{"10.5.0.2", "10.5.0.3"},
	}

	assert.Equal(t, "wipe 2 LVM volume groups", plan.Prompt().Expected)
}
