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

	"google.golang.org/grpc/codes"

	"github.com/siderolabs/talos/internal/integration/base"
	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
)

// HypervisorDisabledSuite checks the distribution boundary on a running node.
type HypervisorDisabledSuite struct {
	base.APISuite
}

// SuiteName identifies the live exclusion checks.
func (suite *HypervisorDisabledSuite) SuiteName() string {
	return "api.HypervisorDisabledSuite"
}

// TestExcludedFeatures checks configuration, RPC dispatch and service registration.
func (suite *HypervisorDisabledSuite) TestExcludedFeatures() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	nodeCtx := client.WithNode(ctx, suite.RandomDiscoveredNodeInternalIP())

	for _, kind := range []string{"VirtualMachineConfig", "VirtualMachineProfileConfig", "ContentLibraryConfig", "StoragePoolConfig"} {
		_, err := suite.Client.ApplyConfiguration(nodeCtx, &machine.ApplyConfigurationRequest{
			Data:   []byte(fmt.Sprintf("apiVersion: v1alpha1\nkind: %s\nname: w3-slim-probe\n", kind)),
			DryRun: true,
		})
		suite.Require().ErrorContains(err, kind+" is not supported by HeimdallOS")
		suite.T().Logf("%s rejected: %v", kind, err)
	}

	_, err := machine.NewHypervisorServiceClient(suite.Client.Conn()).Start(nodeCtx,
		&machine.VirtualMachineStartRequest{Name: "w3-slim-nonexistent"})
	suite.Require().Equal(codes.Unimplemented, client.StatusCode(err))
	suite.T().Logf("HypervisorService is unimplemented: %v", err)

	stream, err := machine.NewContentLibraryServiceClient(suite.Client.Conn()).List(nodeCtx,
		&machine.ContentLibraryServiceListRequest{LibraryId: "w3-slim-nonexistent"})
	if err == nil {
		_, err = stream.Recv()
	}

	suite.Require().Equal(codes.Unimplemented, client.StatusCode(err))
	suite.T().Logf("ContentLibraryService is unimplemented: %v", err)

	services, err := suite.Client.ServiceList(nodeCtx)
	suite.Require().NoError(err)
	suite.Require().Len(services.Messages, 1)

	for _, service := range services.Messages[0].Services {
		suite.Require().NotContains([]string{"hypervisord", "contentlibraryd", "libvirtd"}, service.Id)
	}

	suite.T().Log("no hypervisor, content library or libvirt service registered")
}

// TestNoLibvirtSockets verifies that dormant source has not started a daemon.
func (suite *HypervisorDisabledSuite) TestNoLibvirtSockets() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	nodeCtx := client.WithNode(ctx, suite.RandomDiscoveredNodeInternalIP())
	stream, err := suite.Client.LS(nodeCtx, &machine.ListRequest{
		Root: "/run", Recurse: true, RecursionDepth: 2,
	})
	suite.Require().NoError(err)

	for {
		info, recvErr := stream.Recv()
		if errors.Is(recvErr, io.EOF) {
			break
		}

		suite.Require().NoError(recvErr)
		suite.Require().Empty(info.Error)
		suite.Require().NotContains(info.Name, "/libvirt/")
	}

	suite.T().Log("no libvirt socket below /run")
}

func init() {
	allSuites = append(allSuites, new(HypervisorDisabledSuite))
}
