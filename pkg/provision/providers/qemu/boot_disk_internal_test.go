// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package qemu

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBootIndexArg(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string

		driver    string
		bootOrder string
		uefi      bool

		expected string
	}{
		{name: "the system disk comes first with a BIOS", driver: "virtio", bootOrder: "cd", expected: ",bootindex=1"},
		{name: "UEFI finds the disk itself", driver: "virtio", bootOrder: "cd", uefi: true},
		{name: "the network stays first", driver: "virtio", bootOrder: "nc"},
		{name: "an IDE disk has no device to put the index on", driver: "ide", bootOrder: "cd"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.expected, bootIndexArg(test.driver, test.bootOrder, test.uefi))
		})
	}
}
