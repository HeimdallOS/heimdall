// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package client

import (
	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// DiagnosticsService returns the client of the network diagnostics service of HeimdallOS.
//
// The service answers for the single node the context addresses (client.WithNode);
// it does not fan out to several nodes.
func (c *Client) DiagnosticsService() diagnostics.DiagnosticsClient {
	return diagnostics.NewDiagnosticsClient(c.conn)
}
