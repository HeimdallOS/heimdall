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

// releaseVersion matches a version built from a tag that the HeimdallOS release workflow
// publishes: a final version (v1.15.0), a HeimdallOS version of a Talos tag (v1.15.0-heimdall.2)
// or a weekly edge build (v1.15.0-edge.20261215). The first group is that tag.
//
// git describe adds the number of commits since the tag and the commit hash to a build from a
// later commit (v1.15.0-heimdall.2-5-gabc1234), and -dirty to a build with uncommitted changes.
// Such a build has no release of its own and uses the release of the tag it was built from.
var releaseVersion = regexp.MustCompile(`^(v\d+\.\d+\.\d+(?:-(?:heimdall|edge)\.\d+)?)(?:-\d+-g[0-9a-f]+)?(?:-dirty)?$`)

// ReleaseTag returns the HeimdallOS release tag that the version was built from, and false if
// there is none: a build without tags (a bare commit hash) or a plain go build, which carries
// the upstream tag from gendata (v1.15.0-beta.1).
func ReleaseTag(version string) (string, bool) {
	m := releaseVersion.FindStringSubmatch(version)
	if m == nil {
		return "", false
	}

	return m[1], true
}

// DefaultCNIBundleURL returns the URL of the CNI bundle that the QEMU provisioner downloads
// when the host lacks the CNI plugins.
//
// A binary built from a release tag, or from a later commit, downloads the bundle of that
// release. A build with no release tag downloads the bundle of the latest release.
// The URL keeps constants.ArchVariable, which the provisioner replaces with the host architecture.
func DefaultCNIBundleURL(version string) string {
	asset := fmt.Sprintf("talosctl-cni-bundle-%s.tar.gz", constants.ArchVariable)

	if tag, ok := ReleaseTag(version); ok {
		return fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", ReleaseRepository, tag, asset)
	}

	return fmt.Sprintf("https://github.com/%s/releases/latest/download/%s", ReleaseRepository, asset)
}
