// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import "testing"

func TestDeveloperToolSurface(t *testing.T) {
	root := command()
	for _, name := range []string{"create", "destroy", "show"} {
		cmd, _, err := root.Find([]string{"cluster", name})
		if err != nil || cmd.Name() != name || cmd.Hidden {
			t.Fatalf("missing cluster %s: %v", name, err)
		}
		if flag := cmd.Flags().Lookup("provisioner"); flag != nil && flag.Value.String() != "qemu" {
			t.Fatalf("%s defaults to %s", name, flag.Value.String())
		}
	}
	for _, cmd := range root.Commands() {
		if cmd.Name() != "cluster" && !cmd.Hidden {
			t.Errorf("unexpected public command: %s", cmd.Name())
		}
	}
	cmd, _, err := root.Find([]string{"qemu-launch"})
	if err != nil || cmd.Name() != "qemu-launch" || !cmd.Hidden {
		t.Fatal("the provisioner cannot launch its subprocess")
	}
}

func TestDeveloperToolRejectsOtherProvisioners(t *testing.T) {
	root := command()
	root.SetArgs([]string{"cluster", "create", "--provisioner", "docker"})
	if err := root.Execute(); err == nil {
		t.Fatal("non-QEMU provisioner accepted")
	}
}

func TestDeveloperToolRejectsUnavailableImageCache(t *testing.T) {
	root := command()
	root.SetArgs([]string{"cluster", "create", "dev", "--image-cache-path", "/tmp/cache"})
	if err := root.Execute(); err == nil {
		t.Fatal("image cache accepted without its server entry point")
	}
}
