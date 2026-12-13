// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

//go:build integration_api

package api

import (
	"fmt"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siderolabs/talos/pkg/machinery/api/common"
	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// TestExplicitContainerKind selects a container by name without changing any real service configuration.
func (suite *ContainersSuite) TestExplicitContainerKind() {
	ctx, name, _ := suite.setupContainer("log-kind")
	marker := "CONTAINER_KIND_" + uuid.NewString()
	suite.PatchMachineConfig(ctx, suite.shellContainer(name, "printf '%s\\n' '"+marker+"'; sleep 3600"))
	suite.assertContainerLogged(ctx, name, marker)

	for _, kind := range []machine.LogKind{machine.LogKind_LOG_KIND_UNSPECIFIED, machine.LogKind_LOG_KIND_CONTAINER} {
		stream, logsErr := suite.Client.LogsWithKind(ctx, constants.TalosContainersContainerdNamespace,
			common.ContainerDriver_CONTAINERD, name, false, -1, kind)
		suite.Require().NoError(logsErr)

		body, readErr := readKindLogs(stream)
		suite.Require().NoError(readErr)
		suite.Assert().Contains(string(body), marker)
	}

	// The same raw ID in the system namespace never selects the declared-container buffer:
	// virtual machine logs are not supported, and no service has this name.
	for _, test := range []struct {
		kind machine.LogKind
		code codes.Code
	}{
		{
			kind: machine.LogKind_LOG_KIND_VM,
			code: codes.Unimplemented,
		},
		{
			kind: machine.LogKind_LOG_KIND_SERVICE,
			// Unregistered service buffers return a plain error, preserving
			// the legacy gRPC Unknown status.
			code: codes.Unknown,
		},
	} {
		stream, logsErr := suite.Client.LogsWithKind(ctx, constants.SystemContainerdNamespace,
			common.ContainerDriver_CONTAINERD, name, false, -1, test.kind)
		if logsErr == nil {
			_, logsErr = readKindLogs(stream)
		}

		suite.Assert().Equal(test.code, client.StatusCode(logsErr), "kind %s returned %v", test.kind, logsErr)

		if test.kind == machine.LogKind_LOG_KIND_SERVICE {
			suite.Assert().Equal(fmt.Sprintf("log %q was not registered", name), status.Convert(logsErr).Message())
		}
	}
}
