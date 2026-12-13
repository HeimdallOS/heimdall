// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDelegationPreservesArguments(t *testing.T) {
	for _, verb := range []string{"create", "destroy", "show"} {
		args := []string{"cluster", verb, "--name", "name with spaces", "--state", "/tmp/a'b"}
		call, ok, err := delegation(args)
		if err != nil || !ok || call.Program != "heimdall-qemu" || !reflect.DeepEqual(call.Args, args) {
			t.Fatalf("delegation: %+v %v %v", call, ok, err)
		}
	}
	call, ok, err := delegation([]string{"migrate-names", "plan", "--context", "production"})
	if err != nil || !ok || !reflect.DeepEqual(call.Args, []string{"heimdall", "migrate-names", "plan", "--context", "production"}) {
		t.Fatalf("migration delegation: %+v %v %v", call, ok, err)
	}
	if _, _, err := delegation([]string{"cluster", "logs"}); err == nil {
		t.Fatal("unsupported lifecycle command was delegated")
	}
}

func TestConfigurationTranslationDoesNotPrintSecrets(t *testing.T) {
	file := filepath.Join(t.TempDir(), "node's config.yaml")
	if err := os.WriteFile(file, []byte("secret-marker"), 0o600); err != nil {
		t.Fatal(err)
	}
	call, err := parse(t, []string{"apply-config", "-n", "worker-1", "-f", file, "--mode", "try", "--timeout", "2m", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Spec struct{ Config, Mode, TryTimeout string }
	}
	if err := json.Unmarshal([]byte(call.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.Spec.Config != "secret-marker" || body.Spec.Mode != "try" || body.Spec.TryTimeout != "2m" {
		t.Fatalf("bad envelope: %+v", body)
	}
	if strings.Contains(display(call), "secret-marker") {
		t.Fatal("printed command leaked the configuration")
	}
	if !strings.Contains(display(call), "python3") || call.Args[2] != apiPath+"machineconfigs?dryRun=All" {
		t.Fatalf("bad printed/request command: %s", display(call))
	}
	if _, err := parse(t, []string{"apply-config", "-n", "worker-1", "-f", file, "--timeout", "2m"}); err == nil {
		t.Fatal("timeout was silently ignored without try mode")
	}
}

func TestUpgradeTranslation(t *testing.T) {
	call, err := parse(t, []string{"upgrade", "-n", "worker-1", "--image", "ghcr.io/heimdallos/installer:test", "--reboot-mode", "powercycle"})
	if err != nil {
		t.Fatal(err)
	}
	if call.Args[2] != apiPath+"upgrades" || !strings.Contains(call.Body, `"rebootMode":"powercycle"`) {
		t.Fatalf("bad upgrade: %+v", call)
	}
	if _, err := parse(t, []string{"upgrade", "-n", "worker-1"}); err == nil {
		t.Fatal("upgrade accepted no image")
	}
}
