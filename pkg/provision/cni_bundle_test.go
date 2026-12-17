// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provision_test

import (
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/provision"
)

func TestDefaultCNIBundleURL(t *testing.T) {
	t.Parallel()

	const (
		tagged = "https://github.com/HeimdallOS/heimdall/releases/download/%s/talosctl-cni-bundle-${ARCH}.tar.gz"
		latest = "https://github.com/HeimdallOS/heimdall/releases/latest/download/talosctl-cni-bundle-${ARCH}.tar.gz"
	)

	for _, tc := range []struct {
		version string
		want    string
	}{
		{version: "v1.15.0", want: strings.Replace(tagged, "%s", "v1.15.0", 1)},
		{version: "v1.15.0-heimdall.2", want: strings.Replace(tagged, "%s", "v1.15.0-heimdall.2", 1)},
		{version: "v1.15.0-edge.20261215", want: strings.Replace(tagged, "%s", "v1.15.0-edge.20261215", 1)},
		// A build from a commit without tags carries the short commit hash.
		{version: "8286834", want: latest},
		// A build from a later commit or with uncommitted changes uses the release of its tag.
		{version: "v1.15.0-heimdall.2-5-g8286834", want: strings.Replace(tagged, "%s", "v1.15.0-heimdall.2", 1)},
		{version: "v1.15.0-heimdall.2-5-g8286834-dirty", want: strings.Replace(tagged, "%s", "v1.15.0-heimdall.2", 1)},
		{version: "v1.15.0-heimdall.2-dirty", want: strings.Replace(tagged, "%s", "v1.15.0-heimdall.2", 1)},
		{version: "v1.15.0-dirty", want: strings.Replace(tagged, "%s", "v1.15.0", 1)},
		{version: "v1.15.0-edge.20261215-3-gabcdef12", want: strings.Replace(tagged, "%s", "v1.15.0-edge.20261215", 1)},
		// A later commit after a tag that the release workflow does not publish.
		{version: "v1.15.0-beta.1-5-g8286834", want: latest},
		{version: "8286834-dirty", want: latest},
		{version: "", want: latest},
		// Tags that the release workflow does not publish.
		{version: "v1.15.0-beta.1", want: latest},
		{version: "v1.15.0-e2e.42", want: latest},
	} {
		t.Run(tc.version, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, provision.DefaultCNIBundleURL(tc.version))
		})
	}
}

func TestDefaultCNIBundleURLArchVariable(t *testing.T) {
	t.Parallel()

	// The provisioner substitutes the host architecture the same way.
	url := strings.ReplaceAll(provision.DefaultCNIBundleURL("v1.15.0-heimdall.2"), constants.ArchVariable, runtime.GOARCH)

	assert.Equal(t,
		"https://github.com/HeimdallOS/heimdall/releases/download/v1.15.0-heimdall.2/talosctl-cni-bundle-"+runtime.GOARCH+".tar.gz",
		url,
	)
}
