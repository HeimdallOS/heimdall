// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

import (
	"time"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/resource/meta"
	"github.com/cosi-project/runtime/pkg/resource/protobuf"
	"github.com/cosi-project/runtime/pkg/resource/typed"

	"github.com/siderolabs/talos/pkg/machinery/proto"
)

// TelemetryConfigType is the type of TelemetryConfig resource.
const TelemetryConfigType = resource.Type("TelemetryConfigs.runtime.talos.dev")

// TelemetryConfig resource holds configuration for OTLP telemetry export.
type TelemetryConfig = typed.Resource[TelemetryConfigSpec, TelemetryConfigExtension]

// TelemetryConfigID is a singleton resource ID for TelemetryConfig.
const TelemetryConfigID resource.ID = "telemetry"

// TelemetryConfigSpec describes configuration for OTLP telemetry export.
//
//gotagsrewrite:gen
type TelemetryConfigSpec struct {
	Endpoint           string            `yaml:"endpoint"           protobuf:"1"`
	Insecure           bool              `yaml:"insecure"           protobuf:"2"`
	Interval           time.Duration     `yaml:"interval"           protobuf:"3"`
	ResourceAttributes map[string]string `yaml:"resourceAttributes" protobuf:"4"`
}

// NewTelemetryConfig initializes a TelemetryConfig resource.
func NewTelemetryConfig() *TelemetryConfig {
	return typed.NewResource[TelemetryConfigSpec, TelemetryConfigExtension](
		resource.NewMetadata(NamespaceName, TelemetryConfigType, TelemetryConfigID, resource.VersionUndefined),
		TelemetryConfigSpec{},
	)
}

// TelemetryConfigExtension is auxiliary resource data for TelemetryConfig.
type TelemetryConfigExtension struct{}

// ResourceDefinition implements meta.ResourceDefinitionProvider interface.
func (TelemetryConfigExtension) ResourceDefinition() meta.ResourceDefinitionSpec {
	return meta.ResourceDefinitionSpec{
		Type:             TelemetryConfigType,
		Aliases:          []resource.Type{},
		DefaultNamespace: NamespaceName,
		PrintColumns: []meta.PrintColumn{
			{
				Name:     "Endpoint",
				JSONPath: `{.endpoint}`,
			},
			{
				Name:     "Interval",
				JSONPath: `{.interval}`,
			},
		},
	}
}

func init() {
	proto.RegisterDefaultTypes()

	err := protobuf.RegisterDynamic[TelemetryConfigSpec](TelemetryConfigType, &TelemetryConfig{})
	if err != nil {
		panic(err)
	}
}
