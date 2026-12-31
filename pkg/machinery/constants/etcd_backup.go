// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package constants

import (
	"strconv"
	"time"
)

const (
	// EtcdBackupProcessID is the name of the process that uploads an encrypted etcd snapshot, and of its log.
	EtcdBackupProcessID = "etcd-backup"

	// EtcdBackupExitNotPruned is the exit status of etcd-backup when it has saved the snapshot, but could
	// not delete old ones.
	EtcdBackupExitNotPruned = 3

	// EtcdBackupUserID is the user ID of the etcd-backup process.
	EtcdBackupUserID = 58

	// EtcdBackupTimeout is the longest time a backup can take, from the snapshot to the end of the upload.
	EtcdBackupTimeout = 2 * time.Hour

	// EtcdBackupMutex is the etcd lock that lets one control plane node at a time take a backup.
	EtcdBackupMutex = "heimdall:v1:etcdBackupMutex"

	// EtcdBackupRecordKey is the etcd key with the time and the series of the last backup.
	EtcdBackupRecordKey = "heimdall:v1:etcdBackup"

	// EtcdBackupStagingDirectory is the directory under /var/lib that holds an encrypted snapshot until it is uploaded.
	EtcdBackupStagingDirectory = "etcd-backup"

	// CgroupEtcdBackup is the cgroup name for the etcd-backup process.
	CgroupEtcdBackup = CgroupSystem + "/etcd-backup"

	// CgroupEtcdBackupMaxMemory is the hard memory limit for the etcd-backup process.
	CgroupEtcdBackupMaxMemory = 128 * 1024 * 1024

	// CgroupEtcdBackupMillicores is the CPU weight for the etcd-backup process.
	CgroupEtcdBackupMillicores = 100

	// EtcdBackupMaxProcs is the maximum number of GOMAXPROCS for the etcd-backup process.
	EtcdBackupMaxProcs = 2
)

// EnvEtcdBackupGomemlimit is the environment variable that sets GOMEMLIMIT for the etcd-backup process.
func EnvEtcdBackupGomemlimit() string {
	return "GOMEMLIMIT=" + strconv.Itoa(CgroupEtcdBackupMaxMemory/5*4)
}
