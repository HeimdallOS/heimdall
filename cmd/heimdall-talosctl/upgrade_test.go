// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestUpgradeTranslation(t *testing.T) {
	call, err := parse(t, []string{"upgrade", "-n", "cp-1", "--image", "ghcr.io/heimdallos/installer:v1.15.0-heimdall.5", "--stage", "--force", "--reboot-mode", "powercycle"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"create", "--raw", apiPath + "upgrades", "-f", "-"}; !reflect.DeepEqual(call.Args, want) {
		t.Fatalf("got %q, want %q", call.Args, want)
	}
	var body struct {
		Kind string
		Spec map[string]any
	}
	if err := json.Unmarshal([]byte(call.Body), &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"nodeName": "cp-1", "image": "ghcr.io/heimdallos/installer:v1.15.0-heimdall.5", "stage": true, "allowQuorumLoss": true, "rebootMode": "powercycle"}
	if body.Kind != "Upgrade" || !reflect.DeepEqual(body.Spec, want) {
		t.Fatalf("got %s %v, want Upgrade %v", body.Kind, body.Spec, want)
	}
}

// The node API refuses unknown fields, so the alias sends only the fields it was asked for.
func TestUpgradeSendsOnlyRequestedFields(t *testing.T) {
	call, err := parse(t, []string{"upgrade", "-n", "worker-1", "-i", "installer:v2"})
	if err != nil {
		t.Fatal(err)
	}
	var body struct{ Spec map[string]any }
	if err := json.Unmarshal([]byte(call.Body), &body); err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"nodeName": "worker-1", "image": "installer:v2"}; !reflect.DeepEqual(body.Spec, want) {
		t.Fatalf("got %v, want %v", body.Spec, want)
	}
}

func TestUpgradeRejections(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no image", []string{"upgrade", "-n", "worker-1"}, "--image"},
		{"several nodes", []string{"upgrade", "-n", "cp-1,worker-1", "-i", "installer:v2"}, "one --nodes"},
		{"legacy preserve", []string{"upgrade", "-n", "worker-1", "-i", "installer:v2", "--preserve"}, "no translation"},
		{"apply-config", []string{"apply-config", "-n", "worker-1", "-f", "worker.yaml"}, "full talosctl"},
		{"cluster create", []string{"cluster", "create"}, "full talosctl"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parse(t, tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}
