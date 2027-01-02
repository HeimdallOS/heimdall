// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/resource/meta"
	"github.com/cosi-project/runtime/pkg/resource/protobuf"
	"github.com/cosi-project/runtime/pkg/resource/typed"

	"github.com/siderolabs/talos/pkg/machinery/proto"
)

// ManifestOrderType is the type of the ManifestOrder resource.
const ManifestOrderType = resource.Type("ManifestOrders.kubernetes.talos.dev")

// ManifestOrderID is the ID of the ManifestOrder resource.
const ManifestOrderID = resource.ID("manifest-order")

// ManifestOrder lists the bootstrap manifests which the control plane applies one after another.
//
// It is a resource of its own, and not a field of ExtraManifestsConfig, so that the resources which
// talosctl of the same Talos version reads keep their format.
type ManifestOrder = typed.Resource[ManifestOrderSpec, ManifestOrderExtension]

// ManifestOrderSpec describes the order of the bootstrap manifests.
//
//gotagsrewrite:gen
type ManifestOrderSpec struct {
	// Manifests are the IDs of the Manifest resources in the order in which they are applied.
	// Without any, the control plane applies all manifests in one pass.
	Manifests []string `yaml:"manifests" protobuf:"1"`
}

// NewManifestOrder initializes the ManifestOrder resource.
func NewManifestOrder() *ManifestOrder {
	return typed.NewResource[ManifestOrderSpec, ManifestOrderExtension](
		resource.NewMetadata(ControlPlaneNamespaceName, ManifestOrderType, ManifestOrderID, resource.VersionUndefined),
		ManifestOrderSpec{},
	)
}

// ManifestOrderExtension provides auxiliary methods for ManifestOrder.
type ManifestOrderExtension struct{}

// ResourceDefinition implements [typed.Extension] interface.
func (ManifestOrderExtension) ResourceDefinition() meta.ResourceDefinitionSpec {
	return meta.ResourceDefinitionSpec{
		Type:             ManifestOrderType,
		Aliases:          []resource.Type{},
		DefaultNamespace: ControlPlaneNamespaceName,
	}
}

func init() {
	proto.RegisterDefaultTypes()

	if err := protobuf.RegisterDynamic[ManifestOrderSpec](ManifestOrderType, &ManifestOrder{}); err != nil {
		panic(err)
	}
}
