// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package config

import (
	"strings"
	"time"
)

// The files with the S3 credentials in the secret volume that EtcdBackupConfig names.
const (
	EtcdBackupAccessKeyIDFile     = "accessKeyID"
	EtcdBackupSecretAccessKeyFile = "secretAccessKey"
)

// EtcdBackupConfig defines the interface to access the settings of the scheduled etcd backups.
type EtcdBackupConfig interface {
	EtcdBackupConfigSignal()

	// Interval is the time between two backups.
	Interval() time.Duration
	// Endpoint is the HTTPS origin of the S3 service.
	Endpoint() string
	// Region is the signing region of the bucket.
	Region() string
	// Bucket gets the encrypted snapshots.
	Bucket() string
	// CredentialsVolume is the name of the secret InlineDataVolumeConfig with the credentials.
	CredentialsVolume() string
	// Keep is the number of snapshots to keep.
	Keep() int
	// Recipients are the age public keys that the snapshots are encrypted for.
	Recipients() []string
}

// EtcdBackupCredentials returns the S3 credentials for the etcd backups. A credential is empty if the
// configuration has no secret volume of that name, or if the volume does not have its file.
func EtcdBackupCredentials(cfg Config) (accessKeyID, secretAccessKey string) {
	backup := cfg.EtcdBackupConfig()
	if backup == nil {
		return "", ""
	}

	for _, volume := range cfg.InlineDataVolumeConfigs() {
		if volume.Name() != backup.CredentialsVolume() || !volume.Secret() {
			continue
		}

		for _, file := range volume.Files() {
			// a YAML block scalar ends with a line break, which is not a part of the credential
			contents := strings.TrimSpace(file.Contents)

			switch file.Path {
			case EtcdBackupAccessKeyIDFile:
				accessKeyID = contents
			case EtcdBackupSecretAccessKeyFile:
				secretAccessKey = contents
			}
		}
	}

	return accessKeyID, secretAccessKey
}
