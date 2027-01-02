// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package resources_test

import (
	"testing"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/resource/meta"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siderolabs/talos/pkg/machinery/redactable"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	networkres "github.com/siderolabs/talos/pkg/machinery/resources/network"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

// TestNodeAPISecrets checks that nodeapi reads the secrets of its own connections and no others.
func TestNodeAPISecrets(t *testing.T) {
	t.Parallel()

	raw, wrapped := setup(t)

	require.NoError(t, registry.NewNamespaceRegistry(raw).Register(t.Context(), etcd.NamespaceName, "etcd resources"))
	require.NoError(t, registry.NewNamespaceRegistry(raw).Register(t.Context(), config.NamespaceName, "configuration"))

	for _, r := range []meta.ResourceWithRD{
		&secrets.API{}, &secrets.Kubernetes{}, &secrets.KubernetesRoot{}, &etcd.ClientSpec{}, &config.MachineConfig{},
	} {
		require.NoError(t, registry.NewResourceRegistry(raw).Register(t.Context(), r))
	}

	for _, test := range []struct {
		namespace    resource.Namespace
		resourceType resource.Type
		allowed      bool
	}{
		{networkres.NamespaceName, networkres.LinkStatusType, true},
		{secrets.NamespaceName, secrets.APIType, true},
		{secrets.NamespaceName, secrets.KubernetesType, true},
		{secrets.NamespaceName, secrets.KubernetesRootType, true},
		{etcd.NamespaceName, etcd.ClientSpecType, true},
		{secrets.NamespaceName, secrets.OSRootType, false},
		{config.NamespaceName, config.MachineConfigType, false},
		{networkres.NamespaceName, networkres.LinkSpecType, false},
	} {
		t.Run(test.resourceType, func(t *testing.T) {
			t.Parallel()

			ctx := request(t.Context(), role.NodeAPI, redactable.ModeDisabled)

			_, err := wrapped.Get(ctx, resource.NewMetadata(test.namespace, test.resourceType, "any", resource.VersionUndefined))

			if test.allowed {
				// the state is empty, so an allowed read finds nothing
				assert.True(t, state.IsNotFoundError(err), "got %v", err)
			} else {
				assert.Equal(t, codes.PermissionDenied, status.Code(err), "got %v", err)
			}
		})
	}
}
