// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api

package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/distribution/reference"
	"github.com/siderolabs/go-procfs/procfs"
	"github.com/stretchr/testify/assert"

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
	base.K8sSuite

	ctx       context.Context //nolint:containedctx
	ctxCancel context.CancelFunc

	node    string
	nodeCtx context.Context //nolint:containedctx
}

// SuiteName returns the name of the suite.
func (suite *RegistrydSuite) SuiteName() string {
	return "api.RegistrydSuite"
}

// SetupTest picks a node and skips the test if the node has no image cache.
func (suite *RegistrydSuite) SetupTest() {
	suite.ctx, suite.ctxCancel = context.WithTimeout(context.Background(), 5*time.Minute)
	suite.node = suite.RandomDiscoveredNodeInternalIP()
	suite.nodeCtx = client.WithNode(suite.ctx, suite.node)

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
	suite.Assert().NoError(suite.requestCachedImage())
}

// TestRestartsAfterKill kills the process, and expects machined to start a new one which serves images.
func (suite *RegistrydSuite) TestRestartsAfterKill() {
	node, err := suite.GetK8sNodeByInternalIP(suite.ctx, suite.node)
	suite.Require().NoError(err)

	pod, err := suite.NewPrivilegedPod("registryd-kill")
	suite.Require().NoError(err)

	pod = pod.WithNodeName(node.Name)

	suite.Require().NoError(pod.Create(suite.ctx, 2*time.Minute))

	defer pod.Delete(suite.ctx) //nolint:errcheck

	killed := suite.registrydPID()
	suite.Require().NotZero(killed, "registryd does not run")

	_, stderr, err := pod.Exec(suite.ctx, fmt.Sprintf("kill -9 %d", killed))
	suite.Require().NoError(err, stderr)

	start := time.Now()

	suite.Require().EventuallyWithT(func(collect *assert.CollectT) {
		asserts := assert.New(collect)

		pid := suite.registrydPID()
		asserts.NotZero(pid, "registryd does not run")
		asserts.NotEqual(killed, pid, "registryd still has the PID that was killed")
		asserts.NoError(suite.requestCachedImage())
	}, time.Minute, time.Second)

	suite.T().Logf("registryd served images again after %s", time.Since(start).Round(time.Second))

	suite.AssertServicesRunning(suite.ctx, suite.node, map[string]string{constants.RegistrydServiceID: "Running"})
}

// requestCachedImage asks registryd for the manifest of an image that every node needs.
func (suite *RegistrydSuite) requestCachedImage() error {
	image, err := reference.ParseNamed(images.DefaultSandboxImage)
	if err != nil {
		return fmt.Errorf("parsing the image name: %w", err)
	}

	tagged, ok := image.(reference.Tagged)
	if !ok {
		return fmt.Errorf("the image %s has no tag", image)
	}

	url := fmt.Sprintf(
		"http://%s/v2/%s/manifests/%s?ns=%s",
		constants.RegistrydListenAddress, reference.Path(image), tagged.Tag(), reference.Domain(image),
	)

	stream, err := suite.Client.DiagnosticsService().HTTPCheck(suite.nodeCtx, &diagnostics.HTTPCheckRequest{Url: url})
	if err != nil {
		return fmt.Errorf("starting a request on the node: %w", err)
	}

	var result *diagnostics.HTTPCheckResult

	for {
		event, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return fmt.Errorf("waiting for the answer from %s: %w", url, err)
		}

		result = event.GetResult()
	}

	if !result.GetSuccess() || result.GetStatusCode() != http.StatusOK {
		return fmt.Errorf("%s answered with status %d: %s", url, result.GetStatusCode(), result.GetError())
	}

	return nil
}

// registrydPID returns the PID of registryd on the node, or zero if it does not run.
func (suite *RegistrydSuite) registrydPID() int32 {
	resp, err := suite.Client.Processes(suite.nodeCtx)
	suite.Require().NoError(err)

	for _, msg := range resp.GetMessages() {
		for _, process := range msg.GetProcesses() {
			if process.GetCommand() == constants.RegistrydServiceID {
				return process.GetPid()
			}
		}
	}

	return 0
}

// TestProcess checks that registryd can do no more than it needs to.
func (suite *RegistrydSuite) TestProcess() {
	pid := suite.registrydPID()
	suite.Require().NotZero(pid, "registryd does not run as a process of its own")

	proc := fmt.Sprintf("/proc/%d/", pid)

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

func init() {
	allSuites = append(allSuites, new(RegistrydSuite))
}
