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

// NodeMetricsType is the type of the resource that holds the certificate of the node metrics endpoint.
const NodeMetricsType = resource.Type("NodeMetricsCertificates.secrets.talos.dev")

// NodeMetricsID is the ID of the NodeMetrics resource.
const NodeMetricsID = resource.ID("node-metrics")

// NodeMetrics holds the certificate and key that the node presents to Prometheus.
type NodeMetrics = typed.Resource[NodeMetricsCertsSpec, NodeMetricsExtension]

// NodeMetricsCertsSpec describes the certificate of the node metrics endpoint.
//
//gotagsrewrite:gen
type NodeMetricsCertsSpec struct {
	// Server is the server certificate, issued from the machine CA, and its key.
	Server *x509.PEMEncodedCertificateAndKey `yaml:"server" protobuf:"1"`
}

// NewNodeMetrics initializes the NodeMetrics resource.
func NewNodeMetrics() *NodeMetrics {
	return typed.NewResource[NodeMetricsCertsSpec, NodeMetricsExtension](
		resource.NewMetadata(NamespaceName, NodeMetricsType, NodeMetricsID, resource.VersionUndefined),
		NodeMetricsCertsSpec{},
	)
}

// NodeMetricsExtension provides auxiliary methods for NodeMetrics.
type NodeMetricsExtension struct{}

// ResourceDefinition implements meta.ResourceDefinitionProvider interface.
func (NodeMetricsExtension) ResourceDefinition() meta.ResourceDefinitionSpec {
	return meta.ResourceDefinitionSpec{
		Type:             NodeMetricsType,
		Aliases:          []resource.Type{},
		DefaultNamespace: NamespaceName,
		Sensitivity:      meta.Sensitive,
	}
}

func init() {
	proto.RegisterDefaultTypes()

	if err := protobuf.RegisterDynamic[NodeMetricsCertsSpec](NodeMetricsType, &NodeMetrics{}); err != nil {
		panic(err)
	}
}
