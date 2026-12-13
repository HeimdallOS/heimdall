// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

//go:build integration_api

package api

import (
	"bytes"
	"io"

	"google.golang.org/grpc/codes"

	"github.com/siderolabs/talos/pkg/machinery/api/common"
	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// TestExplicitServiceKind preserves omitted-kind semantics on a live service.
func (suite *LogsSuite) TestExplicitServiceKind() {
	legacy, err := suite.Client.Logs(suite.nodeCtx, constants.SystemContainerdNamespace,
		common.ContainerDriver_CONTAINERD, "machined", false, 5)
	suite.Require().NoError(err)
	legacyBody, err := readKindLogs(legacy)
	suite.Require().NoError(err)
	suite.Require().NotEmpty(legacyBody)

	explicit, err := suite.Client.LogsWithKind(suite.nodeCtx, constants.SystemContainerdNamespace,
		common.ContainerDriver_CONTAINERD, "machined", false, 5, machine.LogKind_LOG_KIND_SERVICE)
	suite.Require().NoError(err)
	explicitBody, err := readKindLogs(explicit)
	suite.Require().NoError(err)
	// Do not compare a moving log tail byte-for-byte. Both routes must return
	// actual service data and honor the same line limit.
	suite.Require().NotEmpty(explicitBody)
	suite.Assert().LessOrEqual(bytes.Count(legacyBody, []byte("\n")), 5)
	suite.Assert().LessOrEqual(bytes.Count(explicitBody, []byte("\n")), 5)

	stream, err := suite.Client.LogsWithKind(suite.nodeCtx, constants.SystemContainerdNamespace,
		common.ContainerDriver_CONTAINERD, "machined", false, 5, machine.LogKind_LOG_KIND_VM)
	suite.Require().NoError(err)
	_, err = readKindLogs(stream)
	suite.Assert().Equal(codes.Unimplemented, client.StatusCode(err),
		"VM selection must not fall back to service logs: %v", err)
}

func readKindLogs(stream machine.MachineService_LogsClient) ([]byte, error) {
	reader, err := client.ReadStream(stream)
	if err != nil {
		return nil, err
	}

	body, readErr := io.ReadAll(io.LimitReader(reader, (512<<10)+1))
	closeErr := reader.Close()

	if readErr != nil {
		return nil, readErr
	}

	if len(body) > 512<<10 {
		return nil, io.ErrShortBuffer
	}

	return body, closeErr
}
