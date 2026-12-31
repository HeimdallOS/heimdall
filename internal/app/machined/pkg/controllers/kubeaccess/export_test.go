// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubeaccess

import (
	"context"

	"go.uber.org/zap"
	clientgo "k8s.io/client-go/kubernetes"
)

// Publish makes publish available to the tests.
func (ctrl *MachineCAController) Publish(ctx context.Context, logger *zap.Logger, client clientgo.Interface, namespaces []string, bundle string) error {
	return ctrl.publish(ctx, logger, client, machineCATargets{namespaces: namespaces}, bundle)
}

// CleanUp makes cleanUp available to the tests, for a node which publishes nothing.
func (ctrl *MachineCAController) CleanUp(ctx context.Context, logger *zap.Logger, client clientgo.Interface) error {
	return ctrl.cleanUp(ctx, logger, client, machineCATargets{}, false)
}

// Resync makes sync available to the tests, as it runs without a change on the node.
func (ctrl *MachineCAController) Resync(ctx context.Context, logger *zap.Logger, client clientgo.Interface, namespaces []string, bundle string) error {
	return ctrl.sync(ctx, logger, client, machineCATargets{namespaces: namespaces}, bundle, false)
}

// NewKubernetesClient makes newKubernetesClient available to the tests.
var NewKubernetesClient = newKubernetesClient
