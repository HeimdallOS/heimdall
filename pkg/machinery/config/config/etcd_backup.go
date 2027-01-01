// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package config

import (
	"fmt"
	"strings"
	"time"
)

// The files in the secret volume that EtcdBackupConfig names.
const (
	EtcdBackupAccessKeyIDFile     = "accessKeyID"
	EtcdBackupSecretAccessKeyFile = "secretAccessKey"
	EtcdBackupHMACKeyFile         = "hmacKey"
)

// EtcdBackupMinHMACKeyLength is the number of characters that an HMAC key has at least.
const EtcdBackupMinHMACKeyLength = 32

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
	// CredentialsVolume is the name of the secret InlineDataVolumeConfig with the credentials and the HMAC key.
	CredentialsVolume() string
	// Keep is the number of snapshots to keep. With zero, the nodes never delete a snapshot.
	Keep() int
	// Recipients are the age public keys that the snapshots are encrypted for.
	Recipients() []string
}

// EtcdBackupSecrets are the contents of the secret volume that EtcdBackupConfig names.
type EtcdBackupSecrets struct {
	AccessKeyID, SecretAccessKey string
	// HMACKey authenticates the snapshots. It never leaves the control plane nodes and the operators.
	HMACKey string
}

// ReadEtcdBackupSecrets returns the secrets for the etcd backups. It fails if the configuration has no
// secret volume of that name, or if one of the secrets in it is missing or not valid.
func ReadEtcdBackupSecrets(cfg Config, backup EtcdBackupConfig) (EtcdBackupSecrets, error) {
	files := secretFiles(cfg, backup.CredentialsVolume())
	secrets := EtcdBackupSecrets{
		AccessKeyID:     files[EtcdBackupAccessKeyIDFile],
		SecretAccessKey: files[EtcdBackupSecretAccessKeyFile],
		HMACKey:         files[EtcdBackupHMACKeyFile],
	}

	if secrets.AccessKeyID == "" || secrets.SecretAccessKey == "" || secrets.HMACKey == "" {
		return EtcdBackupSecrets{}, fmt.Errorf("credentialsSecret %q should name an InlineDataVolumeConfig with \"secret: true\" and the files %q, %q and %q",
			backup.CredentialsVolume(), EtcdBackupAccessKeyIDFile, EtcdBackupSecretAccessKeyFile, EtcdBackupHMACKeyFile)
	}

	if len(secrets.HMACKey) < EtcdBackupMinHMACKeyLength {
		return EtcdBackupSecrets{}, fmt.Errorf("the file %q in the InlineDataVolumeConfig %q should have at least %d characters, for example the output of \"openssl rand -hex 32\"",
			EtcdBackupHMACKeyFile, backup.CredentialsVolume(), EtcdBackupMinHMACKeyLength)
	}

	return secrets, nil
}

// secretFiles returns the contents of the files in a secret volume by their names.
func secretFiles(cfg Config, volumeName string) map[string]string {
	files := map[string]string{}

	for _, volume := range cfg.InlineDataVolumeConfigs() {
		if volume.Name() != volumeName || !volume.Secret() {
			continue
		}

		for _, file := range volume.Files() {
			// a YAML block scalar ends with a line break, which is not a part of the secret
			files[file.Path] = strings.TrimSpace(file.Contents)
		}
	}

	return files
}
