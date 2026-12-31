// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcdbackup

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/stretchr/testify/require"
)

const testSnapshot = "private snapshot"

func encrypted(t *testing.T) (identity *age.X25519Identity, data []byte) {
	t.Helper()

	identity, err := age.GenerateX25519Identity()
	require.NoError(t, err)

	var buffer bytes.Buffer

	require.NoError(t, Encrypt(&buffer, strings.NewReader(testSnapshot), []string{identity.Recipient().String()}))

	return identity, buffer.Bytes()
}

func TestEncryptedSnapshotCanBeRestored(t *testing.T) {
	identity, data := encrypted(t)
	require.NotContains(t, string(data), testSnapshot)

	var path string

	require.NoError(t, decrypt(bytes.NewReader(data), []age.Identity{identity}, func(name string) error {
		path = name

		content, err := os.ReadFile(name)
		require.NoError(t, err)
		require.Equal(t, testSnapshot, string(content))

		return nil
	}))
	require.NoFileExists(t, path)
}

func TestDamagedSnapshotCannotReachBootstrap(t *testing.T) {
	identity, data := encrypted(t)

	other, err := age.GenerateX25519Identity()
	require.NoError(t, err)

	for _, tc := range []struct {
		name          string
		data          []byte
		identity      age.Identity
		expectedError string
	}{
		{"a truncated snapshot", data[:len(data)-1], identity, "decrypting snapshot"},
		{"the wrong key", data, other, "opening encrypted snapshot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := decrypt(bytes.NewReader(tc.data), []age.Identity{tc.identity}, func(string) error {
				t.Error("bootstrap got a damaged snapshot")

				return nil
			})
			require.ErrorContains(t, err, tc.expectedError)
		})
	}
}

func TestRestoreRejectsUnsafeSourceBeforeAccess(t *testing.T) {
	for _, tc := range []struct{ source, endpoint string }{
		{"s3://bucket", "https://example.org"},
		{"s3://user@bucket/object", "https://example.org"},
		{"s3://bucket/object?query", "https://example.org"},
		{"s3://bucket/object", "http://example.org"},
		{"s3://bucket/object", "https://example.org/path"},
	} {
		t.Run(tc.source+" to "+tc.endpoint, func(t *testing.T) {
			err := Restore(t.Context(), tc.source, tc.endpoint, "region", "", func(string) error {
				t.Error("bootstrap ran with an unsafe source")

				return nil
			})
			require.ErrorContains(t, err, "specify")
		})
	}
}
