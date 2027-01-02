// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package qemu

import "strings"

// bootIndexArg returns the property of the system disk that makes SeaBIOS boot from it.
//
// SeaBIOS tries a single hard disk, and without an index an IDE disk comes before a virtio one. UEFI looks
// for a bootloader on every disk. An index would also put the disk before the network card, so a node that
// boots over the network first gets none.
func bootIndexArg(driver, bootOrder string, uefi bool) string {
	if uefi || !strings.HasPrefix(bootOrder, "c") {
		return ""
	}

	switch driver {
	case "virtio", "ahci", "scsi", "megaraid", "usb":
		return ",bootindex=1"
	default:
		// an IDE disk comes first anyway, and SeaBIOS ignores the index of an NVMe namespace
		return ""
	}
}
