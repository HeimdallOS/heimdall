// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package celmatch_test

import (
	"testing"

	"cel.dev/cel-go/common/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/pkg/celmatch"
	"github.com/siderolabs/talos/pkg/imager/iso"
	blockpb "github.com/siderolabs/talos/pkg/machinery/api/resource/definitions/block"
	"github.com/siderolabs/talos/pkg/machinery/cel/celenv"
)

// TestImageCacheISOFromImager checks that a node finds the image cache on an ISO with the label that the
// imager writes.
func TestImageCacheISOFromImager(t *testing.T) {
	t.Parallel()

	label := iso.VolumeID(iso.Label("v1.15.0", false))

	found, err := celmatch.ImageCacheISO().EvalBool(celenv.VolumeLocator(), map[string]any{
		"volume":      &blockpb.DiscoveredVolumeSpec{Name: "iso9660", Label: label},
		"system_disk": false,
		"boot_disk":   types.OptionalNone,
	})
	require.NoError(t, err)

	assert.True(t, found, "the label is %s", label)
}
