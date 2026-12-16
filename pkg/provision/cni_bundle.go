// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provision

import (
	"fmt"
	"regexp"

	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// ReleaseRepository is the GitHub repository that publishes HeimdallOS releases.
const ReleaseRepository = "HeimdallOS/heimdall"

// releaseTag matches the tags that the HeimdallOS release workflow publishes: a final
// version (v1.15.0), a HeimdallOS version of a Talos tag (v1.15.0-heimdall.2) and a weekly
// edge build (v1.15.0-edge.20261215).
//
// Other versions have no release with a CNI bundle: a build from a commit after a tag
// (v1.15.0-heimdall.2-5-gabc1234), a build without tags (a bare commit hash), a dirty
// build, and a plain go build, which carries the upstream tag from gendata (v1.15.0-beta.1).
var releaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+(-(heimdall|edge)\.\d+)?$`)

// IsReleaseTag reports whether the version is a HeimdallOS release tag rather than a development build.
func IsReleaseTag(version string) bool {
	return releaseTag.MatchString(version)
}

// DefaultCNIBundleURL returns the URL of the CNI bundle that the QEMU provisioner downloads
// when the host lacks the CNI plugins.
//
// A binary built from a release tag downloads the bundle of that release. Any other build
// downloads the bundle of the latest release, because its own version has no release.
// The URL keeps constants.ArchVariable, which the provisioner replaces with the host architecture.
func DefaultCNIBundleURL(version string) string {
	asset := fmt.Sprintf("talosctl-cni-bundle-%s.tar.gz", constants.ArchVariable)

	if IsReleaseTag(version) {
		return fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", ReleaseRepository, version, asset)
	}

	return fmt.Sprintf("https://github.com/%s/releases/latest/download/%s", ReleaseRepository, asset)
}
