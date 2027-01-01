// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/types/etcd"
	"github.com/siderolabs/talos/pkg/machinery/config/validation"
)

type testRuntimeMode struct{}

func (testRuntimeMode) RequiresInstall() bool { return false }
func (testRuntimeMode) InContainer() bool     { return false }
func (testRuntimeMode) String() string        { return "test" }

var _ validation.RuntimeMode = testRuntimeMode{}

func TestEtcdBackupConfigValidate(t *testing.T) {
	t.Run("invalid cron expression", func(t *testing.T) {
		cfg := etcd.NewEtcdBackupConfigV1Alpha1()
		cfg.BackupSchedule = "every six hours"
		cfg.BackupDestination.DestBucket = "test-bucket"

		_, err := cfg.Validate(testRuntimeMode{})
		assert.ErrorContains(t, err, "invalid schedule")
	})

	t.Run("negative retention count", func(t *testing.T) {
		cfg := etcd.NewEtcdBackupConfigV1Alpha1()
		cfg.BackupSchedule = "0 */6 * * *"
		cfg.BackupDestination.DestBucket = "test-bucket"
		cfg.BackupRetention.RetentionCount = -1

		_, err := cfg.Validate(testRuntimeMode{})
		assert.ErrorContains(t, err, "must not be negative")
	})

	t.Run("valid static credentials", func(t *testing.T) {
		cfg := etcd.NewEtcdBackupConfigV1Alpha1()
		cfg.BackupSchedule = "0 */6 * * *"
		cfg.BackupDestination.DestBucket = "test-bucket"
		cfg.BackupDestination.DestCredentials = &etcd.BackupCredentialsV1Alpha1{
			CredAccessKeyID:     "key",
			CredSecretAccessKey: "secret",
		}

		_, err := cfg.Validate(testRuntimeMode{})
		require.NoError(t, err)
	})

	t.Run("mutually exclusive credentials", func(t *testing.T) {
		cfg := etcd.NewEtcdBackupConfigV1Alpha1()
		cfg.BackupSchedule = "0 */6 * * *"
		cfg.BackupDestination.DestBucket = "test-bucket"
		cfg.BackupDestination.DestCredentials = &etcd.BackupCredentialsV1Alpha1{
			CredAccessKeyID:     "key",
			CredSecretAccessKey: "secret",
			CredRoleARN:         "arn:aws:iam::123:role/test",
		}

		_, err := cfg.Validate(testRuntimeMode{})
		assert.ErrorContains(t, err, "mutually exclusive")
	})

	t.Run("incomplete static credentials", func(t *testing.T) {
		cfg := etcd.NewEtcdBackupConfigV1Alpha1()
		cfg.BackupSchedule = "0 */6 * * *"
		cfg.BackupDestination.DestBucket = "test-bucket"
		cfg.BackupDestination.DestCredentials = &etcd.BackupCredentialsV1Alpha1{
			CredAccessKeyID: "key",
			// SecretAccessKey missing
		}

		_, err := cfg.Validate(testRuntimeMode{})
		assert.ErrorContains(t, err, "both accessKeyID and secretAccessKey")
	})

	t.Run("missing schedule", func(t *testing.T) {
		cfg := etcd.NewEtcdBackupConfigV1Alpha1()
		cfg.BackupDestination.DestBucket = "test-bucket"

		_, err := cfg.Validate(testRuntimeMode{})
		assert.ErrorContains(t, err, "schedule is required")
	})

	t.Run("missing bucket", func(t *testing.T) {
		cfg := etcd.NewEtcdBackupConfigV1Alpha1()
		cfg.BackupSchedule = "0 */6 * * *"

		_, err := cfg.Validate(testRuntimeMode{})
		assert.ErrorContains(t, err, "bucket is required")
	})
}

func TestEtcdBackupRetentionDefault(t *testing.T) {
	r := &etcd.BackupRetentionV1Alpha1{}
	assert.Equal(t, 24, r.Count())

	r.RetentionCount = 48
	assert.Equal(t, 48, r.Count())
}

func TestEtcdBackupConfigDeepCopy(t *testing.T) {
	cfg := etcd.ExampleBackupConfig()
	cfg.BackupDestination.DestCredentials = &etcd.BackupCredentialsV1Alpha1{
		CredAccessKeyID:     "key",
		CredSecretAccessKey: "secret",
	}

	cp := cfg.DeepCopy()

	assert.Equal(t, cfg.BackupSchedule, cp.BackupSchedule)
	assert.Equal(t, cfg.BackupDestination.DestBucket, cp.BackupDestination.DestBucket)

	// Mutating the copy's credentials must not affect the original.
	cp.BackupDestination.DestCredentials.CredAccessKeyID = "changed"
	assert.Equal(t, "key", cfg.BackupDestination.DestCredentials.CredAccessKeyID)
}
