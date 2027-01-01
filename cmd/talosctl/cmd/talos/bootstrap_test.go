// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/pkg/etcdbackup"
)

func TestCheckRecoverFlags(t *testing.T) {
	fromS3 := []string{"--recover-from=s3://bucket/key", "--recover-endpoint=https://s3.example.org", "--recover-region=eu"}

	for _, tc := range []struct {
		name          string
		args          []string
		expectedError string
	}{
		{"an empty cluster", nil, ""},
		{"a snapshot file", []string{"--recover-from=db.snapshot", "--recover-skip-hash-check"}, ""},
		{"a snapshot from S3", append(slices.Clone(fromS3), "--recover-identity=key.txt", "--recover-hmac-key=hmac.txt"), ""},
		{"S3 settings without a snapshot", []string{"--recover-endpoint=https://s3.example.org"}, "--recover-endpoint needs a snapshot from S3"},
		{"S3 settings with an empty variable", []string{"--recover-from=", "--recover-identity=key.txt"}, "--recover-identity needs a snapshot from S3"},
		{"S3 settings with a file", []string{"--recover-from=db.snapshot", "--recover-region=eu"}, "--recover-region needs a snapshot from S3"},
		{"a snapshot from S3 without the key", fromS3, "needs --recover-identity"},
		{"a snapshot from S3 without the HMAC key", append(slices.Clone(fromS3), "--recover-identity=key.txt"), "needs --recover-hmac-key"},
		{"no hash check with S3", []string{"--recover-from=s3://bucket/key", "--recover-skip-hash-check"}, "--recover-skip-hash-check does not work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := bootstrapCmdFlags

			t.Cleanup(func() { bootstrapCmdFlags = saved })

			flags := newRecoverFlags()
			require.NoError(t, flags.Parse(tc.args))

			err := checkRecoverFlags(flags)
			if tc.expectedError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.expectedError)
			}
		})
	}
}

func TestOtherClusterWarning(t *testing.T) {
	key := etcdbackup.NewSnapshotKey("production", "series", time.Now())

	require.Empty(t, otherClusterWarning(key, "production"))
	require.Contains(t, otherClusterWarning(key, "staging"), `from the cluster "production", but the node belongs to the cluster "staging"`)
	require.Contains(t, otherClusterWarning(key, ""), "no cluster ID")
	require.Contains(t, otherClusterWarning("etcd.db", "production"), "cannot tell")
}
