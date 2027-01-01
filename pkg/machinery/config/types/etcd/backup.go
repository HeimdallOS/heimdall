// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"errors"
	"fmt"

	"github.com/robfig/cron/v3"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	"github.com/siderolabs/talos/pkg/machinery/config/internal/registry"
	"github.com/siderolabs/talos/pkg/machinery/config/types/meta"
	"github.com/siderolabs/talos/pkg/machinery/config/types/v1alpha1"
	"github.com/siderolabs/talos/pkg/machinery/config/validation"
)

//docgen:jsonschema

// EtcdBackupConfig defines the EtcdBackupConfig configuration document name.
const (
	// EtcdBackupConfig defines the EtcdBackupConfig configuration document name.
	EtcdBackupConfig = "EtcdBackupConfig"

	v1alpha1Version = "v1alpha1"
)

func init() {
	registry.Register(EtcdBackupConfig, func(version string) config.Document {
		switch version {
		case v1alpha1Version:
			return &BackupConfigV1Alpha1{}
		default:
			return nil
		}
	})
}

// Check interfaces.
var (
	_ config.EtcdBackupConfig             = &BackupConfigV1Alpha1{}
	_ config.Validator                    = &BackupConfigV1Alpha1{}
	_ container.V1Alpha1ConflictValidator = &BackupConfigV1Alpha1{}
	_ container.ControlplaneOnlyConfig    = &BackupConfigV1Alpha1{}
)

// BackupConfigV1Alpha1 configures scheduled etcd backups to S3-compatible storage.
//
//	description: |
//	  Configures scheduled snapshots of etcd data to S3-compatible object storage.
//	  This document is only valid on controlplane machines.
//	examples:
//	  - value: exampleEtcdBackupConfigV1Alpha1()
//	alias: EtcdBackupConfig
//	schemaRoot: true
//	schemaMeta: v1alpha1/EtcdBackupConfig
type BackupConfigV1Alpha1 struct {
	meta.Meta `yaml:",inline"`

	//   description: |
	//     Standard cron expression for the backup schedule.
	//   examples:
	//     - value: '"0 */6 * * *"'
	BackupSchedule string `yaml:"schedule"`

	//   description: |
	//     S3 destination configuration.
	BackupDestination BackupDestinationV1Alpha1 `yaml:"destination"`

	//   description: |
	//     Retention policy for stored snapshots.
	BackupRetention BackupRetentionV1Alpha1 `yaml:"retention,omitempty"`
}

// BackupDestinationV1Alpha1 configures the S3 destination.
type BackupDestinationV1Alpha1 struct {
	//   description: |
	//     S3 bucket name.
	DestBucket string `yaml:"bucket"`

	//   description: |
	//     Custom S3 endpoint URL. Omit for AWS. Required for MinIO, Ceph RGW, Cloudflare R2, etc.
	//   examples:
	//     - value: '"https://minio.example.com"'
	DestEndpoint string `yaml:"endpoint,omitempty"`

	//   description: |
	//     Optional key prefix. A trailing slash is recommended.
	//   examples:
	//     - value: '"heimdall/prod/"'
	DestPrefix string `yaml:"prefix,omitempty"`

	//   description: |
	//     AWS region. Required for AWS, ignored by most S3-compatible servers.
	//   examples:
	//     - value: '"eu-central-1"'
	DestRegion string `yaml:"region,omitempty"`

	//   description: |
	//     Use path-style S3 access. Required for MinIO and Ceph RGW.
	DestPathStyle bool `yaml:"pathStyle,omitempty"`

	//   description: |
	//     Credential configuration. Leave absent to use the EC2 instance profile.
	DestCredentials *BackupCredentialsV1Alpha1 `yaml:"credentials,omitempty"`

	//   description: |
	//     Optional PEM-encoded CA certificate for TLS verification.
	//     Needed when the destination uses an internal certificate authority.
	DestTLSCACert string `yaml:"tlsCACert,omitempty"`
}

// BackupCredentialsV1Alpha1 configures S3 credentials.
type BackupCredentialsV1Alpha1 struct {
	//   description: |
	//     Static access key ID.
	CredAccessKeyID string `yaml:"accessKeyID,omitempty"`

	//   description: |
	//     Static secret access key.
	CredSecretAccessKey string `yaml:"secretAccessKey,omitempty"`

	//   description: |
	//     IAM role ARN for IRSA / OIDC web identity.
	//   examples:
	//     - value: '"arn:aws:iam::123456789012:role/heimdall-backup"'
	CredRoleARN string `yaml:"roleARN,omitempty"`

	//   description: |
	//     Path to the OIDC token file on the node filesystem.
	//     The file must be provisioned via EtcFileConfig or an extension.
	//     If absent and roleARN is set, the SDK uses the IMDS OIDC endpoint.
	//   examples:
	//     - value: '"/var/run/secrets/tokens/s3-token"'
	CredWebIdentityTokenFile string `yaml:"webIdentityTokenFile,omitempty"`
}

// BackupRetentionV1Alpha1 configures backup retention.
type BackupRetentionV1Alpha1 struct {
	//   description: |
	//     Number of snapshots to retain per node. Older snapshots are deleted automatically.
	//     Defaults to 24.
	RetentionCount int `yaml:"count,omitempty"`
}

// NewEtcdBackupConfigV1Alpha1 creates a new EtcdBackupConfig config document.
func NewEtcdBackupConfigV1Alpha1() *BackupConfigV1Alpha1 {
	return &BackupConfigV1Alpha1{
		MetaAPIVersion: v1alpha1Version,
		MetaKind:       EtcdBackupConfig,
	}
}

func exampleEtcdBackupConfigV1Alpha1() *BackupConfigV1Alpha1 {
	cfg := NewEtcdBackupConfigV1Alpha1()
	cfg.BackupSchedule = "0 */6 * * *"
	cfg.BackupDestination = BackupDestinationV1Alpha1{
		DestBucket: "my-cluster-backups",
		DestPrefix: "heimdall/prod/",
		DestRegion: "eu-central-1",
	}

	return cfg
}

// Clone implements config.Document interface.
func (s *BackupConfigV1Alpha1) Clone() config.Document {
	return s.DeepCopy()
}

// Validate implements config.Validator interface.
func (s *BackupConfigV1Alpha1) Validate(validation.RuntimeMode, ...validation.Option) ([]string, error) {
	var errs error

	if s.BackupSchedule == "" {
		errs = errors.Join(errs, fmt.Errorf("etcd backup: schedule is required"))
	} else if _, err := cron.ParseStandard(s.BackupSchedule); err != nil {
		errs = errors.Join(errs, fmt.Errorf("etcd backup: invalid schedule %q: %w", s.BackupSchedule, err))
	}

	if s.BackupDestination.DestBucket == "" {
		errs = errors.Join(errs, fmt.Errorf("etcd backup: destination.bucket is required"))
	}

	if s.BackupRetention.RetentionCount < 0 {
		errs = errors.Join(errs, fmt.Errorf("etcd backup: retention.count must not be negative"))
	}

	errs = errors.Join(errs, validateBackupCredentials(s.BackupDestination.DestCredentials))

	return nil, errs
}

func validateBackupCredentials(creds *BackupCredentialsV1Alpha1) error {
	if creds == nil {
		return nil
	}

	var errs error

	hasStatic := creds.CredAccessKeyID != "" || creds.CredSecretAccessKey != ""
	hasWebIdentity := creds.CredRoleARN != ""

	if hasStatic && hasWebIdentity {
		errs = errors.Join(errs, fmt.Errorf("etcd backup: credentials: static and web identity credentials are mutually exclusive"))
	}

	if hasStatic && (creds.CredAccessKeyID == "" || creds.CredSecretAccessKey == "") {
		errs = errors.Join(errs, fmt.Errorf("etcd backup: credentials: both accessKeyID and secretAccessKey must be set together"))
	}

	return errs
}

// V1Alpha1ConflictValidate implements container.V1Alpha1ConflictValidator interface.
//
// EtcdBackupConfig does not conflict with the legacy v1alpha1 format.
func (s *BackupConfigV1Alpha1) V1Alpha1ConflictValidate(*v1alpha1.Config) error {
	return nil
}

// ControlplaneOnlyDocument implements container.ControlplaneOnlyConfig interface.
func (s *BackupConfigV1Alpha1) ControlplaneOnlyDocument() {}

// EtcdBackupConfigSignal implements config.EtcdBackupConfig interface.
func (s *BackupConfigV1Alpha1) EtcdBackupConfigSignal() {}

// Schedule implements config.EtcdBackupConfig interface.
func (s *BackupConfigV1Alpha1) Schedule() string {
	return s.BackupSchedule
}

// Destination implements config.EtcdBackupConfig interface.
func (s *BackupConfigV1Alpha1) Destination() config.EtcdBackupDestination {
	return &s.BackupDestination
}

// Retention implements config.EtcdBackupConfig interface.
func (s *BackupConfigV1Alpha1) Retention() config.EtcdBackupRetention {
	return &s.BackupRetention
}

// Bucket implements config.EtcdBackupDestination interface.
func (d *BackupDestinationV1Alpha1) Bucket() string { return d.DestBucket }

// Endpoint implements config.EtcdBackupDestination interface.
func (d *BackupDestinationV1Alpha1) Endpoint() string { return d.DestEndpoint }

// Prefix implements config.EtcdBackupDestination interface.
func (d *BackupDestinationV1Alpha1) Prefix() string { return d.DestPrefix }

// Region implements config.EtcdBackupDestination interface.
func (d *BackupDestinationV1Alpha1) Region() string { return d.DestRegion }

// PathStyle implements config.EtcdBackupDestination interface.
func (d *BackupDestinationV1Alpha1) PathStyle() bool { return d.DestPathStyle }

// TLSCACert implements config.EtcdBackupDestination interface.
func (d *BackupDestinationV1Alpha1) TLSCACert() string { return d.DestTLSCACert }

// Credentials implements config.EtcdBackupDestination interface.
func (d *BackupDestinationV1Alpha1) Credentials() config.EtcdBackupCredentials {
	if d.DestCredentials == nil {
		return nil
	}

	return d.DestCredentials
}

// AccessKeyID implements config.EtcdBackupCredentials interface.
func (c *BackupCredentialsV1Alpha1) AccessKeyID() string { return c.CredAccessKeyID }

// SecretAccessKey implements config.EtcdBackupCredentials interface.
func (c *BackupCredentialsV1Alpha1) SecretAccessKey() string { return c.CredSecretAccessKey }

// RoleARN implements config.EtcdBackupCredentials interface.
func (c *BackupCredentialsV1Alpha1) RoleARN() string { return c.CredRoleARN }

// WebIdentityTokenFile implements config.EtcdBackupCredentials interface.
func (c *BackupCredentialsV1Alpha1) WebIdentityTokenFile() string {
	return c.CredWebIdentityTokenFile
}

// Count implements config.EtcdBackupRetention interface.
func (r *BackupRetentionV1Alpha1) Count() int {
	if r.RetentionCount == 0 {
		return 24
	}

	return r.RetentionCount
}
