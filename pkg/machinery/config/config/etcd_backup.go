// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package config

// EtcdBackupConfig defines the scheduled etcd backup configuration.
//
// The etcd backup configuration is only present on controlplane machines.
type EtcdBackupConfig interface {
	EtcdBackupConfigSignal()
	// Schedule returns the cron expression for the backup schedule.
	Schedule() string
	// Destination returns the S3 destination configuration.
	Destination() EtcdBackupDestination
	// Retention returns the retention policy.
	Retention() EtcdBackupRetention
}

// EtcdBackupDestination defines the S3 destination for etcd backups.
type EtcdBackupDestination interface {
	// Bucket returns the S3 bucket name.
	Bucket() string
	// Endpoint returns the optional custom S3 endpoint URL (empty string for AWS).
	Endpoint() string
	// Prefix returns the optional key prefix.
	Prefix() string
	// Region returns the optional AWS region.
	Region() string
	// PathStyle returns true if path-style S3 access should be used (MinIO, Ceph).
	PathStyle() bool
	// Credentials returns the optional credential configuration.
	Credentials() EtcdBackupCredentials
	// TLSCACert returns the optional PEM-encoded CA certificate for TLS verification.
	TLSCACert() string
}

// EtcdBackupCredentials defines the credential options for S3 access.
type EtcdBackupCredentials interface {
	// AccessKeyID returns the static access key ID, or empty string.
	AccessKeyID() string
	// SecretAccessKey returns the static secret access key, or empty string.
	SecretAccessKey() string
	// RoleARN returns the IAM role ARN for web identity / IRSA, or empty string.
	RoleARN() string
	// WebIdentityTokenFile returns the path to the OIDC token file, or empty string.
	WebIdentityTokenFile() string
}

// EtcdBackupRetention defines the backup retention policy.
type EtcdBackupRetention interface {
	// Count returns the number of snapshots to retain per node.
	Count() int
}
