// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api

package api

import (
	"context"
	"maps"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/siderolabs/talos/internal/integration/base"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/types/k8s"
)

const (
	workerTaintsLabel = "heimdallos.dev/e2e-zone"
	workerTaintsTaint = "heimdallos.dev/e2e-dedicated"
)

// WorkerNodeTaintsSuite checks what a registered worker does with a taint
// change in its machine configuration (HeimdallOS/heimdall#69).
//
// A worker updates its Node with the kubelet credential, and the
// NodeRestriction admission plugin forbids that credential to change taints.
// The worker must still apply the labels from the same configuration and must
// tell the user, when the configuration is applied, that the taints wait.
type WorkerNodeTaintsSuite struct {
	base.K8sSuite

	ctx       context.Context //nolint:containedctx
	ctxCancel context.CancelFunc
}

// SuiteName implements base.NamedSuite.
func (suite *WorkerNodeTaintsSuite) SuiteName() string {
	return "api.WorkerNodeTaintsSuite"
}

// SetupTest gives every test a deadline for its API calls.
func (suite *WorkerNodeTaintsSuite) SetupTest() {
	suite.ctx, suite.ctxCancel = context.WithTimeout(context.Background(), 5*time.Minute)
}

// TearDownTest releases the deadline of the test.
func (suite *WorkerNodeTaintsSuite) TearDownTest() {
	if suite.ctxCancel != nil {
		suite.ctxCancel()
	}
}

// TestLabelsApplyWhenTaintsCannot adds a label and a taint to a worker in one
// configuration change and checks that the label reaches the Node, the taint
// does not, and the apply response warns about the taint.
func (suite *WorkerNodeTaintsSuite) TestLabelsApplyWhenTaintsCannot() {
	node := suite.RandomDiscoveredNodeInternalIP(machine.TypeWorker)
	nodeCtx := client.WithNode(suite.ctx, node)

	original, err := suite.ReadConfigFromNode(nodeCtx)
	suite.Require().NoError(err)

	if !original.Has(k8s.KubeNodeConfig) {
		suite.T().Skipf("node %q does not have a KubeNodeConfig document", node)
	}

	k8sNode, err := suite.GetK8sNodeByInternalIP(suite.ctx, node)
	suite.Require().NoError(err)

	patched, err := container.PatchDocument(original, func(cfg *k8s.KubeNodeConfigV1Alpha1) error {
		cfg.LabelsConfig = maps.Clone(cfg.LabelsConfig)
		if cfg.LabelsConfig == nil {
			cfg.LabelsConfig = map[string]string{}
		}

		cfg.LabelsConfig[workerTaintsLabel] = "a"

		cfg.TaintsConfig = maps.Clone(cfg.TaintsConfig)
		if cfg.TaintsConfig == nil {
			cfg.TaintsConfig = map[string]string{}
		}

		cfg.TaintsConfig[workerTaintsTaint] = "storage:NoSchedule"

		return nil
	})
	suite.Require().NoError(err)

	suite.T().Cleanup(func() { suite.restoreConfig(node, k8sNode.Name, original) })

	warnings := suite.applyConfig(nodeCtx, patched)
	suite.Assert().True(containsSubstring(warnings, "a worker cannot change the taints of its own Node"),
		"the apply response warns about the taint, got %q", warnings)

	suite.Require().Eventually(func() bool {
		current, err := suite.Clientset.CoreV1().Nodes().Get(suite.ctx, k8sNode.Name, metav1.GetOptions{})

		return err == nil && current.Labels[workerTaintsLabel] == "a"
	}, 2*time.Minute, time.Second, "the label from the same configuration reaches the Node")

	current, err := suite.Clientset.CoreV1().Nodes().Get(suite.ctx, k8sNode.Name, metav1.GetOptions{})
	suite.Require().NoError(err)

	for _, taint := range current.Spec.Taints {
		suite.Assert().NotEqual(workerTaintsTaint, taint.Key, "the kubelet credential cannot add a taint")
	}
}

func (suite *WorkerNodeTaintsSuite) applyConfig(nodeCtx context.Context, cfg config.Provider) []string {
	data, err := cfg.Bytes()
	suite.Require().NoError(err)

	resp, err := suite.Client.ApplyConfiguration(nodeCtx, &machineapi.ApplyConfigurationRequest{
		Data: data,
		Mode: machineapi.ApplyConfigurationRequest_NO_REBOOT,
	})
	suite.Require().NoError(err)

	var warnings []string

	for _, msg := range resp.GetMessages() {
		warnings = append(warnings, msg.GetWarnings()...)
	}

	return warnings
}

// restoreConfig puts the original configuration back and waits until the
// test label is gone, so that later suites see the node as it was.
func (suite *WorkerNodeTaintsSuite) restoreConfig(node, nodeName string, original config.Provider) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	suite.applyConfig(client.WithNode(ctx, node), original)

	suite.Assert().Eventually(func() bool {
		current, err := suite.Clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
		if err != nil {
			return false
		}

		_, hasLabel := current.Labels[workerTaintsLabel]

		return !hasLabel
	}, 2*time.Minute, time.Second, "the test label is removed with the original configuration")
}

func containsSubstring(values []string, substring string) bool {
	for _, v := range values {
		if strings.Contains(v, substring) {
			return true
		}
	}

	return false
}

func init() {
	allSuites = append(allSuites, new(WorkerNodeTaintsSuite))
}
