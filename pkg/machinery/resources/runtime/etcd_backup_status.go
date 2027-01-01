// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

import (
	"time"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/resource/meta"
	"github.com/cosi-project/runtime/pkg/resource/typed"
)

// EtcdBackupStatusType is the type of EtcdBackupStatus resource.
const EtcdBackupStatusType = resource.Type("EtcdBackupStatuses.runtime.heimdallos.dev")

// EtcdBackupStatus resource holds the result of one etcd backup operation.
type EtcdBackupStatus = typed.Resource[EtcdBackupStatusSpec, EtcdBackupStatusExtension]

// EtcdBackupStatusSpec describes the outcome of a single etcd backup.
type EtcdBackupStatusSpec struct {
	// Node is the hostname of the control-plane node that produced the backup.
	Node string `yaml:"node" protobuf:"1"`
	// StartedAt is the time the backup was initiated.
	StartedAt time.Time `yaml:"startedAt" protobuf:"2"`
	// CompletedAt is the time the upload finished.
	CompletedAt time.Time `yaml:"completedAt,omitempty" protobuf:"3"`
	// SizeBytes is the snapshot size in bytes.
	SizeBytes int64 `yaml:"sizeBytes,omitempty" protobuf:"4"`
	// S3Key is the full S3 object key (bucket name excluded).
	S3Key string `yaml:"s3Key,omitempty" protobuf:"5"`
	// MemberID is the etcd member ID in hexadecimal.
	MemberID string `yaml:"memberID,omitempty" protobuf:"6"`
	// Phase is the current state of the backup.
	Phase EtcdBackupPhase `yaml:"phase" protobuf:"7"`
	// Error holds the error message when Phase is EtcdBackupPhaseFailed.
	// It never contains credentials.
	Error string `yaml:"error,omitempty" protobuf:"8"`
}

// EtcdBackupPhase describes the phase of a backup.
type EtcdBackupPhase string

// EtcdBackupPhase values.
const (
	// EtcdBackupPhaseRunning means the backup is in progress.
	EtcdBackupPhaseRunning EtcdBackupPhase = "Running"
	// EtcdBackupPhaseSucceeded means the backup completed successfully.
	EtcdBackupPhaseSucceeded EtcdBackupPhase = "Succeeded"
	// EtcdBackupPhaseFailed means the backup failed.
	EtcdBackupPhaseFailed EtcdBackupPhase = "Failed"
)

// NewEtcdBackupStatus initializes an EtcdBackupStatus resource.
func NewEtcdBackupStatus(id resource.ID) *EtcdBackupStatus {
	return typed.NewResource[EtcdBackupStatusSpec, EtcdBackupStatusExtension](
		resource.NewMetadata(NamespaceName, EtcdBackupStatusType, id, resource.VersionUndefined),
		EtcdBackupStatusSpec{},
	)
}

// DeepCopy generates a deep copy of EtcdBackupStatusSpec.
func (o EtcdBackupStatusSpec) DeepCopy() EtcdBackupStatusSpec {
	var cp EtcdBackupStatusSpec = o
	return cp
}

// EtcdBackupStatusExtension provides auxiliary methods for EtcdBackupStatus.
type EtcdBackupStatusExtension struct{}

// ResourceDefinition implements [typed.Extension] interface.
func (EtcdBackupStatusExtension) ResourceDefinition() meta.ResourceDefinitionSpec {
	return meta.ResourceDefinitionSpec{
		Type:             EtcdBackupStatusType,
		Aliases:          []resource.Type{"etcdbackups"},
		DefaultNamespace: NamespaceName,
		PrintColumns: []meta.PrintColumn{
			{Name: "Node", JSONPath: "{.node}"},
			{Name: "Phase", JSONPath: "{.phase}"},
			{Name: "StartedAt", JSONPath: "{.startedAt}"},
			{Name: "SizeBytes", JSONPath: "{.sizeBytes}"},
		},
	}
}
