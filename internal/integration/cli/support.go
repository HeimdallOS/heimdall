// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

//go:build integration_cli

package cli

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"filippo.io/age"

	"github.com/siderolabs/talos/internal/integration/base"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// SupportSuite verifies support command.
type SupportSuite struct {
	base.CLISuite
}

// SuiteName ...
func (suite *SupportSuite) SuiteName() string {
	return "cli.SupportSuite"
}

// TestSupportNoEncryption does successful support run without encryption.
//
// Encryption is disabled to verify support bundled contents.
func (suite *SupportSuite) TestSupportNoEncryption() {
	node, files := suite.collectBundle()

	for _, name := range []string{
		"dmesg.log",
		"service-logs/apid.log",
		"service-logs/apid.state",
		"service-logs/machined.log",
		"service-logs/machined.state",
		"resources/kernelparamstatuses.runtime.talos.dev.yaml",
		"controller-runtime.log",
		"mounts",
		"processes",
		"io",
		"summary",
	} {
		n := fmt.Sprintf("%s/%s", node, name)
		suite.Require().Contains(files, n, "File %s doesn't exist in the support bundle", n)
	}
}

// TestSupportNoEncryptionKubernetes verifies the Kubernetes contents of an unencrypted support bundle.
func (suite *SupportSuite) TestSupportNoEncryptionKubernetes() {
	if !suite.SupportsKubernetes() {
		suite.T().Skip("cluster doesn't run Kubernetes, so the bundle has no Kubernetes data")
	}

	node, files := suite.collectBundle()

	for _, name := range []string{
		"service-logs/kubelet.log",
		"service-logs/kubelet.state",
	} {
		n := fmt.Sprintf("%s/%s", node, name)
		suite.Require().Contains(files, n, "File %s doesn't exist in the support bundle", n)
	}

	for _, name := range []string{
		"kubernetes-logs/kube-system/kube-apiserver-",
	} {
		n := fmt.Sprintf("%s/%s", node, name)

		found := false

		for fileName := range files {
			if strings.HasPrefix(fileName, n) {
				found = true

				break
			}
		}

		suite.Require().True(found, "File with prefix %s doesn't exist in the support bundle", n)
	}

	for _, name := range []string{
		"kubernetesResources/nodes.yaml",
		"kubernetesResources/systemPods.yaml",
	} {
		suite.Require().Contains(files, name, "File %s doesn't exist in the support bundle", name)
	}
}

// collectBundle collects an unencrypted support bundle from a random control plane node, and
// returns the node and the names of the files in the bundle.
func (suite *SupportSuite) collectBundle() (string, map[string]struct{}) {
	output := filepath.Join(suite.T().TempDir(), "support.zip")

	node := suite.RandomDiscoveredNodeInternalIP(machine.TypeControlPlane)

	suite.RunCLI(
		[]string{"support", "--nodes", node, "-w", "5", "-O", output},
		base.StderrShouldMatch(regexp.MustCompile(`the support bundle is not encrypted`)),
	)

	archive, err := zip.OpenReader(output)
	suite.Require().NoError(err)

	defer archive.Close() //nolint:errcheck

	files := map[string]struct{}{}

	for _, f := range archive.File {
		files[f.Name] = struct{}{}

		if strings.HasSuffix(f.Name, "dmesg.log") {
			suite.Require().Greater(f.UncompressedSize64, uint64(0), "dmesg log is empty")
		}
	}

	return node, files
}

// TestSupportWithEncryption encrypts the bundle to a key passed with --encrypt-to
// and checks that the holder of the matching private key can open it.
func (suite *SupportSuite) TestSupportWithEncryption() {
	identity, err := age.GenerateX25519Identity()
	suite.Require().NoError(err)

	output := filepath.Join(suite.T().TempDir(), "support.zip.age")

	node := suite.RandomDiscoveredNodeInternalIP(machine.TypeControlPlane)

	suite.RunCLI(
		[]string{"support", "--nodes", node, "-w", "5", "-O", output, "--encrypt-to", identity.Recipient().String()},
		base.StderrShouldMatch(regexp.MustCompile(`Encrypting the support bundle to:\n  - age key from command line`)),
	)

	encrypted, err := os.Open(output)
	suite.Require().NoError(err)

	defer encrypted.Close() //nolint:errcheck

	decrypted, err := age.Decrypt(encrypted, identity)
	suite.Require().NoError(err)

	plain, err := io.ReadAll(decrypted)
	suite.Require().NoError(err)

	_, err = zip.NewReader(bytes.NewReader(plain), int64(len(plain)))
	suite.Require().NoError(err, "the decrypted bundle is not a zip archive")
}

func init() {
	allSuites = append(allSuites, new(SupportSuite))
}
