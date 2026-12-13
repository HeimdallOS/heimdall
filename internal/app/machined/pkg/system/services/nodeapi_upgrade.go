// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services

import (
	"context"
	"fmt"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

// Upgrade invokes the same handler as a gRPC upgrade and returns its actor ID.
func (m *nodeAPIMachine) Upgrade(ctx context.Context, req *machineapi.UpgradeRequest) (string, error) {
	resp, err := m.server.Upgrade(ctx, req)
	if err != nil {
		return "", fmt.Errorf("requesting an OS upgrade: %w", err)
	}
	return firstActorID(resp.GetMessages()), nil
}
