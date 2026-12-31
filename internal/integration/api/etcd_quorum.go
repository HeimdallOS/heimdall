// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api

package api

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/siderolabs/talos/internal/integration/base"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/client/multiplex"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// EtcdQuorumSuite verifies that control plane nodes do not take the quorum away from etcd when they stop.
//
// It reboots nodes, and it runs in short mode too, because the unit tests do not use a real etcd.
type EtcdQuorumSuite struct {
	base.APISuite

	ctx       context.Context //nolint:containedctx
	ctxCancel context.CancelFunc

	nodes []string
}

// SuiteName implements the suite interface.
func (suite *EtcdQuorumSuite) SuiteName() string {
	return "api.EtcdQuorumSuite"
}

// SetupTest finds the control plane nodes.
func (suite *EtcdQuorumSuite) SetupTest() {
	if !suite.Capabilities().SupportsReboot {
		suite.T().Skip("cluster doesn't support reboots")
	}

	if suite.Cluster == nil {
		suite.T().Skip("without full cluster state the test cannot wait for a healthy cluster between the reboots")
	}

	suite.ctx, suite.ctxCancel = context.WithTimeout(context.Background(), 30*time.Minute)

	suite.nodes = suite.DiscoverNodeInternalIPsByType(suite.ctx, machine.TypeControlPlane)

	if len(suite.nodes) < 3 {
		suite.T().Skip("the test needs three control plane nodes")
	}

	suite.AssertClusterHealthy(suite.ctx)
}

// TearDownTest cancels the context of the test.
func (suite *EtcdQuorumSuite) TearDownTest() {
	if suite.ctxCancel != nil {
		suite.ctxCancel()
	}
}

// TestRebootAtOnce asks all control plane nodes to reboot at the same moment.
func (suite *EtcdQuorumSuite) TestRebootAtOnce() {
	bootIDs := map[string]string{}

	for _, node := range suite.nodes {
		bootIDs[node] = suite.ReadBootIDWithRetry(client.WithNode(suite.ctx, node), time.Minute)
	}

	responses := multiplex.Unary(suite.ctx, suite.nodes, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, suite.Client.Reboot(ctx)
	})

	var rebooting []string

	for resp := range responses {
		if resp.Err == nil {
			rebooting = append(rebooting, resp.Node)

			continue
		}

		suite.T().Logf("node %s: %s", resp.Node, resp.Err)

		suite.Assert().Equal(codes.FailedPrecondition, client.StatusCode(resp.Err))
		suite.Assert().ErrorContains(resp.Err, "refusing to reboot: etcd has")
	}

	suite.Require().Len(rebooting, len(suite.nodes)-(len(suite.nodes)/2+1), "the nodes which etcd can do without")

	for _, node := range rebooting {
		suite.AssertBootIDChanged(client.WithNode(suite.ctx, node), bootIDs[node], node, 10*time.Minute)
		delete(bootIDs, node)
	}

	suite.ClearConnectionRefused(suite.ctx, rebooting...)
	suite.WaitForBootDone(suite.ctx)
	suite.AssertClusterHealthy(suite.ctx)

	for node, bootID := range bootIDs {
		suite.Assert().Equal(bootID, suite.ReadBootIDWithRetry(client.WithNode(suite.ctx, node), time.Minute), "node %s has rebooted", node)
	}
}

// TestRebootLeader reboots the etcd leader. The other nodes refuse to reboot while it is down, and one
// of them reboots when it is back.
func (suite *EtcdQuorumSuite) TestRebootLeader() {
	leader, follower := suite.findLeader()

	suite.AssertRebooted(suite.ctx, leader, func(nodeCtx context.Context) error {
		if err := suite.Client.Reboot(nodeCtx); err != nil {
			return err
		}

		err := suite.Client.Reboot(client.WithNode(suite.ctx, follower))

		suite.T().Logf("node %s: %v", follower, err)
		suite.Assert().Equal(codes.FailedPrecondition, client.StatusCode(err))

		return nil
	}, 10*time.Minute)

	suite.AssertRebooted(suite.ctx, follower, func(nodeCtx context.Context) error {
		return suite.Client.Reboot(nodeCtx)
	}, 10*time.Minute)
}

func (suite *EtcdQuorumSuite) findLeader() (leader, follower string) {
	for _, node := range suite.nodes {
		resp, err := suite.Client.EtcdStatus(client.WithNode(suite.ctx, node))
		suite.Require().NoError(err)
		suite.Require().NotEmpty(resp.GetMessages())

		member := resp.GetMessages()[0].GetMemberStatus()

		if member.GetLeader() == member.GetMemberId() {
			leader = node
		} else {
			follower = node
		}
	}

	suite.Require().NotEmpty(leader)
	suite.Require().NotEmpty(follower)

	return leader, follower
}

func init() {
	allSuites = append(allSuites, new(EtcdQuorumSuite))
}
