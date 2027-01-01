// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/config/types/etcd"
)

const ageRecipient = "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"

func backupDocument(t *testing.T) *etcd.BackupConfigV1Alpha1 {
	t.Helper()

	provider, err := configloader.NewFromBytes([]byte(`apiVersion: v1alpha1
kind: EtcdBackupConfig
interval: 1h
endpoint: https://s3.example.org
region: us-east-1
bucket: backups
credentialsSecret: snapshot
keep: 3
recipients:
  - ` + ageRecipient + `
`))
	require.NoError(t, err)

	return provider.Documents()[0].(*etcd.BackupConfigV1Alpha1) //nolint:forcetypeassert
}

func TestBackupDocument(t *testing.T) {
	document := backupDocument(t)

	_, err := document.Validate(nil)
	require.NoError(t, err)

	var cfg config.EtcdBackupConfig = document

	require.Equal(t, time.Hour, cfg.Interval())
	require.Equal(t, "https://s3.example.org", cfg.Endpoint())
	require.Equal(t, "us-east-1", cfg.Region())
	require.Equal(t, "backups", cfg.Bucket())
	require.Equal(t, "snapshot", cfg.CredentialsVolume())
	require.Equal(t, 3, cfg.Keep())
	require.Equal(t, []string{ageRecipient}, cfg.Recipients())

	clone := document.Clone().(*etcd.BackupConfigV1Alpha1) //nolint:forcetypeassert
	clone.BackupRecipients[0] = ""

	require.Equal(t, []string{ageRecipient}, cfg.Recipients())
}

func TestBackupDocumentWithoutRetention(t *testing.T) {
	document := backupDocument(t)
	document.BackupKeep = 0

	_, err := document.Validate(nil)
	require.NoError(t, err)

	data, err := encoder.NewEncoder(document).Encode()
	require.NoError(t, err)
	require.NotContains(t, string(data), "keep:")
}

func TestBackupDocumentRejects(t *testing.T) {
	for _, tc := range []struct {
		name          string
		change        func(*etcd.BackupConfigV1Alpha1)
		expectedError string
	}{
		{"an endpoint without TLS", func(b *etcd.BackupConfigV1Alpha1) { b.BackupEndpoint = "http://s3.example.org" }, "HTTPS origin"},
		{"no region", func(b *etcd.BackupConfigV1Alpha1) { b.BackupRegion = "" }, "requires a region"},
		{"an interval under a minute", func(b *etcd.BackupConfigV1Alpha1) { b.BackupInterval = time.Second }, "at least one minute"},
		{"a negative retention", func(b *etcd.BackupConfigV1Alpha1) { b.BackupKeep = -1 }, "negative number"},
		{"no recipient", func(b *etcd.BackupConfigV1Alpha1) { b.BackupRecipients = nil }, "age recipients"},
		{"an empty recipient", func(b *etcd.BackupConfigV1Alpha1) { b.BackupRecipients = []string{""} }, "age X25519"},
		{"a private key", func(b *etcd.BackupConfigV1Alpha1) { b.BackupRecipients = []string{"AGE-SECRET-KEY-1"} }, "age X25519"},
		{"a recipient with two letters swapped", func(b *etcd.BackupConfigV1Alpha1) {
			b.BackupRecipients = []string{"age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcca8p"}
		}, "age X25519"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			document := backupDocument(t)
			tc.change(document)

			_, err := document.Validate(nil)
			require.ErrorContains(t, err, tc.expectedError)
		})
	}
}
