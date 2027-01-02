// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubernetes

import (
	_ "crypto/sha256" // Register the algorithm used in the test references.
	"testing"
)

func TestRetagImage(t *testing.T) {
	const (
		repo   = "registry.example:5000/mirror/kube-apiserver"
		digest = "@sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	)

	for _, tt := range []struct {
		name, image, want string
	}{
		{"keeps the registry port and repository", repo + ":v1.34.0", repo + ":v1.35.0"},
		{"drops the digest when changing a tag", repo + ":v1.34.0" + digest, repo + ":v1.35.0"},
		{"replaces a digest without a tag", repo + digest, repo + ":v1.35.0"},
		{"adds the target tag to a repository", repo, repo + ":v1.35.0"},
		{"preserves a short name", "team/proxy:old", "team/proxy:v1.35.0"},
		{"preserves an IPv6 registry", "[fd00::1]:5000/kubelet:old", "[fd00::1]:5000/kubelet:v1.35.0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := retagImage(tt.image, "1.35.0")
			if err != nil || got != tt.want {
				t.Fatalf("retagImage(%q) = %q, %v, want %q", tt.image, got, err, tt.want)
			}
		})
	}
}

func TestRetagImageRejectsInvalidRepository(t *testing.T) {
	if _, err := retagImage("broken/repo@sha256:bad", "1.35.0"); err == nil {
		t.Fatal("expected an invalid digest to fail")
	}
}
