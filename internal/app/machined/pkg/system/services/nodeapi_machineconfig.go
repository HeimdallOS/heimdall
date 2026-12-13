// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services

import (
	"context"
	"fmt"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

// ApplyConfiguration uses the gRPC handler, including its validation and dry-run path.
func (m *nodeAPIMachine) ApplyConfiguration(ctx context.Context, req *machineapi.ApplyConfigurationRequest) (*machineapi.ApplyConfiguration, error) {
	resp, err := m.server.ApplyConfiguration(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("applying machine configuration: %w", err)
	}
	if len(resp.GetMessages()) != 1 {
		return nil, fmt.Errorf("applying machine configuration returned %d results, expected one", len(resp.GetMessages()))
	}
	return resp.GetMessages()[0], nil
}
