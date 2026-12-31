// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/internal/registry"
	"github.com/siderolabs/talos/pkg/machinery/config/types/meta"
	"github.com/siderolabs/talos/pkg/machinery/config/validation"
	"github.com/siderolabs/talos/pkg/machinery/fipsmode"
)

//docgen:jsonschema

// EtcdBackupConfig identifies the scheduled snapshot document.
const EtcdBackupConfig = "EtcdBackupConfig"

func init() {
	registry.Register(EtcdBackupConfig, func(version string) config.Document {
		if version != "v1alpha1" {
			return nil
		}

		return &BackupConfigV1Alpha1{}
	})
}

// Check interfaces.
var (
	_ config.EtcdBackupConfig = &BackupConfigV1Alpha1{}
	_ config.SecretDocument   = &BackupConfigV1Alpha1{}
	_ config.Validator        = &BackupConfigV1Alpha1{}
)

// BackupConfigV1Alpha1 schedules encrypted snapshots at UTC intervals.
//
//	description: |
//	  One control plane node takes each etcd snapshot, encrypts it with age and uploads it to S3.
//
//	  The objects are named `heimdall/<cluster>/<series>/<time>-<random>.db.age`.
//	  `<cluster>` is the cluster ID in unpadded URL-safe Base64.
//	  Every new and every restored etcd cluster starts a new series.
//
//	  `talosctl get etcdbackupstatus` shows the last backup and the error of a failed one.
//	alias: EtcdBackupConfig
//	schemaRoot: true
//	schemaMeta: v1alpha1/EtcdBackupConfig
type BackupConfigV1Alpha1 struct {
	meta.Meta `yaml:",inline"`
	//   description: |
	//     Time between backups, at least one minute.
	//   schema:
	//     type: string
	//   schemaRequired: true
	BackupInterval time.Duration `yaml:"interval"`
	//   description: |
	//     HTTPS endpoint of the S3 service.
	//   schemaRequired: true
	BackupEndpoint string `yaml:"endpoint"`
	//   description: |
	//     Signing region for the bucket.
	//   schemaRequired: true
	BackupRegion string `yaml:"region"`
	//   description: |
	//     Bucket for encrypted snapshots.
	//     The credentials need the right to write, list and delete objects in it.
	//     Add a lifecycle rule to the bucket that removes incomplete multipart uploads:
	//     a node that loses power during an upload can leave one behind.
	//   schemaRequired: true
	BackupBucket string `yaml:"bucket"`
	//   description: |
	//     Name of an InlineDataVolumeConfig with `secret: true` and the files `accessKeyID` and `secretAccessKey`.
	//   schemaRequired: true
	BackupCredentialsSecret string `yaml:"credentialsSecret"`
	//   description: |
	//     Number of recent snapshots to keep, at least one.
	//     Older snapshots of the same series are deleted after each upload.
	//     If that fails, the backup still counts, and the status shows the error.
	//     Snapshots of other series stay in the bucket until you delete them.
	//   schemaRequired: true
	BackupKeep int `yaml:"keep"`
	//   description: |
	//     Public age X25519 keys. The owner of any of the private keys can decrypt the snapshots.
	//   schemaRequired: true
	BackupRecipients []string `yaml:"recipients"`
}

// Clone isolates the recipient list from future configuration changes.
func (b *BackupConfigV1Alpha1) Clone() config.Document {
	c := *b
	c.BackupRecipients = slices.Clone(b.BackupRecipients)

	return &c
}

// ControlplaneOnlyDocument limits snapshots to control plane machines.
func (*BackupConfigV1Alpha1) ControlplaneOnlyDocument() {}

// EtcdBackupConfigSignal implements config.EtcdBackupConfig interface.
func (*BackupConfigV1Alpha1) EtcdBackupConfigSignal() {}

// Interval implements config.EtcdBackupConfig interface.
func (b *BackupConfigV1Alpha1) Interval() time.Duration { return b.BackupInterval }

// Endpoint implements config.EtcdBackupConfig interface.
func (b *BackupConfigV1Alpha1) Endpoint() string { return b.BackupEndpoint }

// Region implements config.EtcdBackupConfig interface.
func (b *BackupConfigV1Alpha1) Region() string { return b.BackupRegion }

// Bucket implements config.EtcdBackupConfig interface.
func (b *BackupConfigV1Alpha1) Bucket() string { return b.BackupBucket }

// CredentialsVolume implements config.EtcdBackupConfig interface.
func (b *BackupConfigV1Alpha1) CredentialsVolume() string { return b.BackupCredentialsSecret }

// Keep implements config.EtcdBackupConfig interface.
func (b *BackupConfigV1Alpha1) Keep() int { return b.BackupKeep }

// Recipients implements config.EtcdBackupConfig interface.
func (b *BackupConfigV1Alpha1) Recipients() []string { return b.BackupRecipients }

// Validate requires an explicit destination and encryption policy.
func (b *BackupConfigV1Alpha1) Validate(validation.RuntimeMode, ...validation.Option) ([]string, error) {
	if err := b.validate(); err != nil {
		return nil, err
	}

	if fipsmode.Strict() {
		return []string{"etcd backups do not work in strict FIPS mode, because age encrypts them with X25519"}, nil
	}

	return nil, nil
}

func (b *BackupConfigV1Alpha1) validate() error {
	if !ValidBackupEndpoint(b.BackupEndpoint) {
		return errors.New("etcd backup endpoint must be an HTTPS origin")
	}

	if b.BackupRegion == "" || b.BackupBucket == "" || strings.ContainsAny(b.BackupBucket, "/\\") || b.BackupCredentialsSecret == "" {
		return errors.New("etcd backup requires a region, bucket and credentialsSecret")
	}

	if b.BackupInterval < time.Minute || b.BackupKeep < 1 || len(b.BackupRecipients) == 0 {
		return errors.New("etcd backup requires an interval of at least one minute, positive retention and age recipients")
	}

	if i := slices.IndexFunc(b.BackupRecipients, func(r string) bool { return !validAgeRecipient(r) }); i >= 0 {
		return fmt.Errorf("etcd backup requires age X25519 public keys, but %q is not one", b.BackupRecipients[i])
	}

	return nil
}

// Redact hides the credentials reference in exported configurations.
func (b *BackupConfigV1Alpha1) Redact(replacement string) {
	b.BackupCredentialsSecret = replacement
}

// ValidBackupEndpoint reports whether an S3 endpoint is a bare HTTPS origin.
func ValidBackupEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)

	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/")
}
