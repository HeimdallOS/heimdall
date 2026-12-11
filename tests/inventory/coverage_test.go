// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompilePattern(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		pattern string
		id      string
		match   bool
	}{
		{"config.v1alpha1.machine.network.*", "config.v1alpha1.machine.network.interfaces[].bond.mode", true},
		{"config.v1alpha1.machine.network.*", "config.v1alpha1.machine.network", false},
		{"config.v1alpha1.machine.network*", "config.v1alpha1.machine.network", true},
		{"config.v1alpha1.machine.network.interfaces[].mtu", "config.v1alpha1.machine.network.interfaces[].mtu", true},
		{"config.v1alpha1.machine.network.interfaces[].mtu", "config.v1alpha1.machine.network.interfacesX.mtu", false},
		{"api.machine.MachineService.Re????", "api.machine.MachineService.Reboot", true},
		{"api.machine.MachineService.Re????", "api.machine.MachineService.Reset", false},
		{"talosctl.get", "talosctl.get.--namespace", false},
		{"talosctl.get*", "talosctl.get.--namespace", true},
	} {
		if got := compilePattern(tc.pattern).MatchString(tc.id); got != tc.match {
			t.Errorf("pattern %q on %q: got %v, want %v", tc.pattern, tc.id, got, tc.match)
		}
	}
}

func TestReport(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	write := func(name, content string) {
		t.Helper()

		path := filepath.Join(dir, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("inventory.yaml", `version: 1
categories:
  api_method:
    - id: api.machine.MachineService.Reboot
    - id: api.machine.MachineService.Reset
  kernel_arg:
    - id: kernel.talos.platform
`)
	write("scenarios/reboot/scenario.yaml", "covers:\n  - api.machine.MachineService.Reboot\n  - api.machine.Gone\n")
	write("scenarios/README.md", "not a scenario\n")

	inv, err := readInventory(filepath.Join(dir, "inventory.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	patterns, scenarios, err := readScenarios(filepath.Join(dir, "scenarios"))
	if err != nil {
		t.Fatal(err)
	}

	r := buildReport(inv, patterns, scenarios)

	if r.Scenarios != 1 || r.Covered != 1 || r.Total != 3 {
		t.Fatalf("got %d scenarios covering %d of %d, want 1 covering 1 of 3", r.Scenarios, r.Covered, r.Total)
	}

	if len(r.Categories) != 2 || r.Categories[0].Category != "api_method" ||
		strings.Join(r.Categories[0].Uncovered, ",") != "api.machine.MachineService.Reset" {
		t.Fatalf("unexpected categories: %+v", r.Categories)
	}

	if len(r.Unmatched) != 1 || r.Unmatched[0].Pattern != "api.machine.Gone" {
		t.Fatalf("unexpected unmatched entries: %+v", r.Unmatched)
	}

	var md strings.Builder

	if err := writeMarkdown(&md, r); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(md.String(), "| api_method | 1 | 2 | 50.0% |") {
		t.Fatalf("markdown report lacks the api_method row:\n%s", md.String())
	}
}

func TestMissingScenariosDirectory(t *testing.T) {
	t.Parallel()

	patterns, scenarios, err := readScenarios(filepath.Join(t.TempDir(), "absent"))
	if err != nil || scenarios != 0 || len(patterns) != 0 {
		t.Fatalf("got %d patterns, %d scenarios, error %v; want none and no error", len(patterns), scenarios, err)
	}
}
