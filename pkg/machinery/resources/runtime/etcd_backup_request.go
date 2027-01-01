// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

import (
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/resource/meta"
	"github.com/cosi-project/runtime/pkg/resource/typed"
)

// EtcdBackupRequestType is the type of EtcdBackupRequest resource.
const EtcdBackupRequestType = resource.Type("EtcdBackupRequests.runtime.heimdallos.dev")

// EtcdBackupRequestID is the singleton ID for the EtcdBackupRequest resource.
const EtcdBackupRequestID = resource.ID("backup-request")

// EtcdBackupRequest resource is a singleton that signals the backup controller to
// run a manual backup immediately, outside the cron schedule.
type EtcdBackupRequest = typed.Resource[EtcdBackupRequestSpec, EtcdBackupRequestExtension]

// EtcdBackupRequestSpec carries the manual-trigger flag.
type EtcdBackupRequestSpec struct {
	// Manual is true when a manual backup has been requested and not yet started.
	Manual bool `yaml:"manual" protobuf:"1"`
}

// NewEtcdBackupRequest initializes the EtcdBackupRequest singleton.
func NewEtcdBackupRequest() *EtcdBackupRequest {
	return typed.NewResource[EtcdBackupRequestSpec, EtcdBackupRequestExtension](
		resource.NewMetadata(NamespaceName, EtcdBackupRequestType, EtcdBackupRequestID, resource.VersionUndefined),
		EtcdBackupRequestSpec{},
	)
}

// DeepCopy generates a deep copy of EtcdBackupRequestSpec.
func (o EtcdBackupRequestSpec) DeepCopy() EtcdBackupRequestSpec {
	var cp EtcdBackupRequestSpec = o
	return cp
}

// EtcdBackupRequestExtension provides auxiliary methods for EtcdBackupRequest.
type EtcdBackupRequestExtension struct{}

// ResourceDefinition implements [typed.Extension] interface.
func (EtcdBackupRequestExtension) ResourceDefinition() meta.ResourceDefinitionSpec {
	return meta.ResourceDefinitionSpec{
		Type:             EtcdBackupRequestType,
		Aliases:          []resource.Type{},
		DefaultNamespace: NamespaceName,
		PrintColumns:     []meta.PrintColumn{},
	}
}
