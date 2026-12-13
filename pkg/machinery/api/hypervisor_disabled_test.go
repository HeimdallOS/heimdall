// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package api_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/api"
	"github.com/siderolabs/talos/pkg/machinery/resources"
)

func TestDormantHypervisorHasNoServedAPI(t *testing.T) {
	t.Parallel()

	for _, file := range api.AllAPIs() {
		for i := range file.Services().Len() {
			name := string(file.Services().Get(i).FullName())
			require.NotEqual(t, "machine.HypervisorService", name)
			require.NotEqual(t, "machine.ContentLibraryService", name)
		}
	}
}

func TestDormantHypervisorHasNoRegisteredResource(t *testing.T) {
	t.Parallel()

	for _, resource := range resources.All() {
		name := string(resource.ResourceDefinition().Type)
		require.NotContains(t, name, ".hypervisor.")
		require.False(t, strings.HasPrefix(name, "StoragePool"), name)
	}
}
