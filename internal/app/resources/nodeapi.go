// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package resources

import (
	"slices"

	"github.com/cosi-project/runtime/pkg/resource"

	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

// nodeAPISecrets are the sensitive resources that nodeapi needs for its own connections.
var nodeAPISecrets = []resource.Type{
	// the certificates for other nodes and for clients of the node API
	secrets.APIType,
	// the cluster CA, which issues the certificate that kube-apiserver checks
	secrets.KubernetesRootType,
	// the kubeconfig for the cluster API
	secrets.KubernetesType,
	// the client certificate for the etcd members
	etcd.ClientSpecType,
}

// readsInFull reports whether one of the roles may read a sensitive resource type without redaction.
func readsInFull(roles role.Set, resourceType resource.Type) bool {
	if roles.Includes(role.Admin) {
		return true
	}

	return roles.Includes(role.NodeAPI) && slices.Contains(nodeAPISecrets, resourceType)
}
