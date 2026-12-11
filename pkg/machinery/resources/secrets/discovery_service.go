// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package secrets

import (
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/resource/meta"
	"github.com/cosi-project/runtime/pkg/resource/protobuf"
	"github.com/cosi-project/runtime/pkg/resource/typed"
	"github.com/siderolabs/crypto/x509"

	"github.com/siderolabs/talos/pkg/machinery/proto"
)

// DiscoveryServiceType is the type of the resource that holds the certificate of the
// discovery service running on a control plane node.
const DiscoveryServiceType = resource.Type("DiscoveryServiceCertificates.secrets.talos.dev")

// DiscoveryServiceID is the ID of the DiscoveryService resource.
const DiscoveryServiceID = resource.ID("discovery-service")

// DiscoveryService holds the certificate and key that the discovery service on a
// control plane node presents to the nodes of its cluster.
type DiscoveryService = typed.Resource[DiscoveryServiceCertsSpec, DiscoveryServiceExtension]

// DiscoveryServiceCertsSpec describes the certificate of the in-cluster discovery service.
//
//gotagsrewrite:gen
type DiscoveryServiceCertsSpec struct {
	// AcceptedCAs are the machine CAs that nodes use to verify the server.
	AcceptedCAs []*x509.PEMEncodedCertificate `yaml:"acceptedCAs" protobuf:"1"`
	// Server is the server certificate, issued from the machine CA, and its key.
	Server *x509.PEMEncodedCertificateAndKey `yaml:"server" protobuf:"2"`
}

// NewDiscoveryService initializes the DiscoveryService resource.
func NewDiscoveryService() *DiscoveryService {
	return typed.NewResource[DiscoveryServiceCertsSpec, DiscoveryServiceExtension](
		resource.NewMetadata(NamespaceName, DiscoveryServiceType, DiscoveryServiceID, resource.VersionUndefined),
		DiscoveryServiceCertsSpec{},
	)
}

// DiscoveryServiceExtension provides auxiliary methods for DiscoveryService.
type DiscoveryServiceExtension struct{}

// ResourceDefinition implements meta.ResourceDefinitionProvider interface.
func (DiscoveryServiceExtension) ResourceDefinition() meta.ResourceDefinitionSpec {
	return meta.ResourceDefinitionSpec{
		Type:             DiscoveryServiceType,
		Aliases:          []resource.Type{},
		DefaultNamespace: NamespaceName,
		Sensitivity:      meta.Sensitive,
	}
}

func init() {
	proto.RegisterDefaultTypes()

	if err := protobuf.RegisterDynamic[DiscoveryServiceCertsSpec](DiscoveryServiceType, &DiscoveryService{}); err != nil {
		panic(err)
	}
}
