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
