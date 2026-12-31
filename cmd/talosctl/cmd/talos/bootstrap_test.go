// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckRecoverFlags(t *testing.T) {
	for _, tc := range []struct {
		name          string
		args          []string
		expectedError string
	}{
		{"an empty cluster", nil, ""},
		{"a snapshot file", []string{"--recover-from=db.snapshot", "--recover-skip-hash-check"}, ""},
		{"a snapshot from S3", []string{"--recover-from=s3://bucket/key", "--recover-endpoint=https://s3.example.org", "--recover-region=eu", "--recover-identity=key.txt"}, ""},
		{"S3 settings without a snapshot", []string{"--recover-endpoint=https://s3.example.org"}, "--recover-endpoint needs a snapshot from S3"},
		{"S3 settings with an empty variable", []string{"--recover-from=", "--recover-identity=key.txt"}, "--recover-identity needs a snapshot from S3"},
		{"S3 settings with a file", []string{"--recover-from=db.snapshot", "--recover-region=eu"}, "--recover-region needs a snapshot from S3"},
		{"a snapshot from S3 without the key", []string{"--recover-from=s3://bucket/key", "--recover-endpoint=https://s3.example.org", "--recover-region=eu"}, "needs --recover-identity"},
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
