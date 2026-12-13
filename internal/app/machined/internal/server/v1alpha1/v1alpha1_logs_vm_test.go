// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	runtime "github.com/siderolabs/talos/internal/app/machined/internal/server/v1alpha1"
	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// TestLogsVirtualMachineKindUnsupported checks that a request for virtual machine logs is refused
// before the server looks for any log, and that the error says why.
func TestLogsVirtualMachineKindUnsupported(t *testing.T) {
	t.Parallel()

	err := (&runtime.Server{}).Logs(&machine.LogsRequest{
		Namespace: constants.SystemContainerdNamespace,
		Id:        "vm1",
		Kind:      machine.LogKind_LOG_KIND_VM,
	}, nil)
	require.Error(t, err)

	assert.Equal(t, codes.Unimplemented, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "the embedded hypervisor was removed")
	assert.Contains(t, status.Convert(err).Message(), "use KubeVirt or Cozystack")
}
