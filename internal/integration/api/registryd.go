// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api

package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/distribution/reference"
	"github.com/siderolabs/go-procfs/procfs"

	"github.com/siderolabs/talos/internal/integration/base"
	"github.com/siderolabs/talos/internal/pkg/selinux/selabel"
	"github.com/siderolabs/talos/pkg/images"
	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/cri"
)

// RegistrydSuite verifies the server of the image cache on the nodes which have one.
type RegistrydSuite struct {
	base.APISuite

	ctx       context.Context //nolint:containedctx
	ctxCancel context.CancelFunc

	nodeCtx context.Context //nolint:containedctx
}

// SuiteName returns the name of the suite.
func (suite *RegistrydSuite) SuiteName() string {
	return "api.RegistrydSuite"
}

// SetupTest picks a node and skips the test if the node has no image cache.
func (suite *RegistrydSuite) SetupTest() {
	suite.ctx, suite.ctxCancel = context.WithTimeout(context.Background(), 2*time.Minute)
	suite.nodeCtx = client.WithNode(suite.ctx, suite.RandomDiscoveredNodeInternalIP())

	cache, err := safe.StateGetByID[*cri.ImageCacheConfig](suite.nodeCtx, suite.Client.State(), cri.ImageCacheConfigID)
	suite.Require().NoError(err)

	if cache.TypedSpec().Status != cri.ImageCacheStatusReady {
		suite.T().Fatalf("the node has no image cache, its status is %s", cache.TypedSpec().Status)
	}
}

// TearDownTest cancels the context of the test.
func (suite *RegistrydSuite) TearDownTest() {
	if suite.ctxCancel != nil {
		suite.ctxCancel()
	}
}

// TestServesCachedImage asks for an image that every node needs.
func (suite *RegistrydSuite) TestServesCachedImage() {
	image, err := reference.ParseNamed(images.DefaultSandboxImage)
	suite.Require().NoError(err)

	tagged, ok := image.(reference.Tagged)
	suite.Require().True(ok)

	url := fmt.Sprintf(
		"http://%s/v2/%s/manifests/%s?ns=%s",
		constants.RegistrydListenAddress, reference.Path(image), tagged.Tag(), reference.Domain(image),
	)

	stream, err := suite.Client.DiagnosticsService().HTTPCheck(suite.nodeCtx, &diagnostics.HTTPCheckRequest{Url: url})
	suite.Require().NoError(err)

	var result *diagnostics.HTTPCheckResult

	for {
		event, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}

		suite.Require().NoError(err)

		result = event.GetResult()
	}

	suite.Assert().True(result.GetSuccess(), result.GetError())
	suite.Assert().EqualValues(200, result.GetStatusCode(), url)
}

// TestProcess checks that registryd can do no more than it needs to.
func (suite *RegistrydSuite) TestProcess() {
	resp, err := suite.Client.Processes(suite.nodeCtx)
	suite.Require().NoError(err)

	found := false

	for _, msg := range resp.GetMessages() {
		for _, process := range msg.GetProcesses() {
			if process.GetCommand() != constants.RegistrydServiceID {
				continue
			}

			found = true
			proc := fmt.Sprintf("/proc/%d/", process.GetPid())

			status := suite.ReadFile(suite.nodeCtx, proc+"status")
			suite.Assert().Contains(status, "CapPrm:\t0000000000000000\nCapEff:\t0000000000000000\nCapBnd:\t0000000000000000")
			suite.Assert().Contains(status, "Uid:\t59\t59\t59\t59\nGid:\t59\t59\t59\t59")
			suite.Assert().Regexp(`(?m)^Groups:\s*$`, status)

			suite.Assert().Contains(suite.ReadFile(suite.nodeCtx, proc+"cgroup"), "0::/"+constants.CgroupRegistryd)
			suite.Assert().Contains(suite.ReadFile(suite.nodeCtx, proc+"environ"), constants.EnvRegistrydGomemlimit())

			if procfs.NewCmdline(suite.ReadCmdline(suite.nodeCtx)).Get(constants.KernelParamSELinux).First() != nil {
				suite.Assert().Contains(suite.ReadFile(suite.nodeCtx, proc+"attr/current"), selabel.Registryd())
			}
		}
	}

	suite.Assert().True(found, "registryd does not run as a process of its own")
}

func init() {
	allSuites = append(allSuites, new(RegistrydSuite))
}
