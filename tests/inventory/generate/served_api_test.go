// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import "testing"

func TestInventoryExcludesUnservedSchemas(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		id     string
		served bool
	}{
		{"api.machine.MachineService", true},
		{"api.machine.MachineService.Reboot", true},
		{"api.signerapi.SignerService.Sign", true},
		{"api.machine.HypervisorService", false},
		{"api.machine.HypervisorService.Reboot", false},
		{"api.machine.ContentLibraryService.List", false},
		{"api.machine.MachineServiceImpostor.Reboot", false},
	} {
		t.Run(test.id, func(t *testing.T) {
			if got := registeredAPIItem(Item{ID: test.id}); got != test.served {
				t.Fatalf("served = %v, want %v", got, test.served)
			}
		})
	}
}
