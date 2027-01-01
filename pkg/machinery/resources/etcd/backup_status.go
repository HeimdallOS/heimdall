// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"time"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/resource/meta"
	"github.com/cosi-project/runtime/pkg/resource/protobuf"
	"github.com/cosi-project/runtime/pkg/resource/typed"

	"github.com/siderolabs/talos/pkg/machinery/proto"
)

// BackupStatusType is the type of the BackupStatus resource.
const BackupStatusType = resource.Type("EtcdBackupStatuses.etcd.talos.dev")

// BackupStatusID is the ID of the only BackupStatus resource.
const BackupStatusID = resource.ID("etcd")

// BackupStatus shows whether the scheduled etcd backups work.
type BackupStatus = typed.Resource[BackupStatusSpec, BackupStatusExtension]

// BackupStatusSpec describes the backups of the cluster as this machine knows them.
//
//gotagsrewrite:gen
type BackupStatusSpec struct {
	// LastBackup is the time of the last backup that any control plane machine has taken.
	LastBackup time.Time `yaml:"lastBackup,omitempty" protobuf:"1"`
	// Location is the URL of the last backup.
	Location string `yaml:"location,omitempty" protobuf:"2"`
	// NextAttempt is the time when this machine checks again whether a backup is due.
	NextAttempt time.Time `yaml:"nextAttempt" protobuf:"3"`
	// Error is the reason why the last attempt of this machine failed, or why it could not delete old backups.
	Error string `yaml:"error,omitempty" protobuf:"4"`
}

// NewBackupStatus initializes a BackupStatus resource.
func NewBackupStatus() *BackupStatus {
	return typed.NewResource[BackupStatusSpec, BackupStatusExtension](
		resource.NewMetadata(NamespaceName, BackupStatusType, BackupStatusID, resource.VersionUndefined),
		BackupStatusSpec{},
	)
}

// BackupStatusExtension provides auxiliary methods for BackupStatus.
type BackupStatusExtension struct{}

// ResourceDefinition implements [typed.Extension] interface.
func (BackupStatusExtension) ResourceDefinition() meta.ResourceDefinitionSpec {
	return meta.ResourceDefinitionSpec{
		Type:             BackupStatusType,
		DefaultNamespace: NamespaceName,
		PrintColumns: []meta.PrintColumn{
			{
				Name:     "Last Backup",
				JSONPath: "{.lastBackup}",
			},
			{
				Name:     "Next Attempt",
				JSONPath: "{.nextAttempt}",
			},
			{
				Name:     "Error",
				JSONPath: "{.error}",
			},
		},
	}
}

func init() {
	proto.RegisterDefaultTypes()

	err := protobuf.RegisterDynamic[BackupStatusSpec](BackupStatusType, &BackupStatus{})
	if err != nil {
		panic(err)
	}
}
