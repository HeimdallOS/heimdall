// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_cli

package cli

import (
	"os"
	"path/filepath"
	"regexp"

	"github.com/siderolabs/talos/internal/integration/base"
)

// TestReplaceAndTarget checks that both commands apply patches in argument order.
// The JSON Patch test only passes when the strategic patch removed the old address.
func (suite *ApplyConfigSuite) TestReplaceAndTarget() {
	if suite.Cluster == nil {
		suite.T().Skip("requires a disposable QEMU or Docker cluster")
	}

	const links = `
---
apiVersion: v1alpha1
kind: DummyLinkConfig
name: patch-a
addresses: [{address: 192.0.2.1/32}]
---
apiVersion: v1alpha1
kind: DummyLinkConfig
name: patch-b
addresses: [{address: 192.0.2.2/32}]
`
	const replace = `apiVersion: v1alpha1
kind: DummyLinkConfig
name: patch-b
addresses: [{$patch: replace}, {address: 192.0.2.3/32}]`
	const target = `target: {kind: DummyLinkConfig, name: patch-b}
patch:
  - {op: test, path: /addresses, value: [{address: 192.0.2.3/32}]}
  - {op: replace, path: /addresses/0/address, value: 192.0.2.4/32}`

	path := filepath.Join(suite.T().TempDir(), "links.yaml")
	suite.Require().NoError(os.WriteFile(path, []byte(links), 0o600))

	out, _ := suite.RunCLI([]string{"machineconfig", "patch", path, "--patch", replace, "--patch", target})
	suite.Require().Contains(out, "192.0.2.1/32")
	suite.Require().Contains(out, "192.0.2.4/32")
	suite.Require().NotContains(out, "192.0.2.2/32")

	node := suite.RandomDiscoveredNodeInternalIP()
	current, _ := suite.RunCLI([]string{"get", "--nodes", node, "mc", "v1alpha1", "-o", "jsonpath={.spec}"})
	suite.Require().NoError(os.WriteFile(path, []byte(current+links), 0o600))

	suite.RunCLI([]string{
		"apply-config", "--nodes", node, "--dry-run", "--file", path, "--config-patch", replace, "--config-patch", target,
	}, base.StdoutEmpty(), base.StderrNotEmpty(),
		base.StderrShouldMatch(regexp.MustCompile(`192\.0\.2\.1/32`)),
		base.StderrShouldMatch(regexp.MustCompile(`192\.0\.2\.4/32`)),
		base.StderrShouldNotMatch(regexp.MustCompile(`192\.0\.2\.[23]/32`)),
	)
}
