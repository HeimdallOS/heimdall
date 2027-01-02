// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcdbackup

import (
	"bytes"
	"cmp"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/stretchr/testify/require"
)

const (
	testSnapshot = "private snapshot"
	testHMACKey  = "0123456789abcdef0123456789abcdef"
)

// bucketWithSnapshot returns a bucket in which a node has saved a snapshot.
func bucketWithSnapshot(t *testing.T) (fake *fakeS3, store *Store, key string, identity *age.X25519Identity) {
	t.Helper()

	// the test finds files that a restore leaves behind there
	t.Setenv("TMPDIR", t.TempDir())

	identity, err := age.GenerateX25519Identity()
	require.NoError(t, err)

	fake, store = newFakeS3(t)
	store.partSize = 64 // the upload has several parts
	key = testKey("cluster", "a", 1)

	data, hmac := seal(t, key, testSnapshot, identity)
	require.NoError(t, store.Save(t.Context(), Object{Key: key, HMAC: hmac}, strings.NewReader(data), int64(len(data)), 0))

	return fake, store, key, identity
}

// seal does what machined does with a snapshot.
func seal(t *testing.T, key, snapshot string, identity *age.X25519Identity) (data, hmac string) {
	t.Helper()

	var buffer bytes.Buffer

	authenticator := NewAuthenticator(testHMACKey, key)
	require.NoError(t, Encrypt(io.MultiWriter(&buffer, authenticator), strings.NewReader(snapshot), []string{identity.Recipient().String()}))

	return buffer.String(), authenticator.HMAC()
}

func requireNoFilesLeft(t *testing.T) {
	t.Helper()

	entries, err := os.ReadDir(os.TempDir())
	require.NoError(t, err)
	require.Empty(t, entries, "the restore must remove its files")
}

func TestSavedSnapshotCanBeRestored(t *testing.T) {
	fake, store, key, identity := bucketWithSnapshot(t)
	require.NotContains(t, fake.objects[key].data, testSnapshot)

	called := false

	require.NoError(t, store.restore(t.Context(), key, testHMACKey, []age.Identity{identity}, func(name string) error {
		called = true

		content, err := os.ReadFile(name)
		require.NoError(t, err)
		require.Equal(t, testSnapshot, string(content))

		dir, err := os.Stat(filepath.Dir(name))
		require.NoError(t, err)
		require.Zero(t, dir.Mode().Perm()&0o077, "other users must not reach the decrypted snapshot")

		return nil
	}))
	require.True(t, called)
	requireNoFilesLeft(t)
}

// TestOnlySnapshotsOfTheNodesAreRestored has what somebody can do who can write to the bucket and knows
// the public keys from the machine configuration.
func TestOnlySnapshotsOfTheNodesAreRestored(t *testing.T) {
	const notValid, noHMAC = "HMAC is not valid", "no HMAC in its metadata"

	for _, tc := range []struct {
		name          string
		change        func(t *testing.T, object *fakeObject, key string, identity *age.X25519Identity)
		hmacKey       string
		expectedError string
	}{
		{
			name: "a snapshot that somebody else has encrypted",
			change: func(t *testing.T, object *fakeObject, key string, identity *age.X25519Identity) {
				object.data, _ = seal(t, key, "a database with another administrator", identity)
				object.hmac = ""
			},
			expectedError: noHMAC,
		},
		{
			name: "the same with the HMAC of the real snapshot",
			change: func(t *testing.T, object *fakeObject, key string, identity *age.X25519Identity) {
				object.data, _ = seal(t, key, "a database with another administrator", identity)
			},
			expectedError: notValid,
		},
		{
			name: "another snapshot of the cluster under this name",
			change: func(t *testing.T, object *fakeObject, _ string, identity *age.X25519Identity) {
				object.data, object.hmac = seal(t, testKey("cluster", "a", 0), "an old database", identity)
			},
			expectedError: notValid,
		},
		{
			name: "a snapshot without its end",
			change: func(_ *testing.T, object *fakeObject, _ string, _ *age.X25519Identity) {
				object.data = object.data[:len(object.data)-1]
			},
			expectedError: notValid,
		},
		{
			name:          "a snapshot of a cluster with another HMAC key",
			change:        func(*testing.T, *fakeObject, string, *age.X25519Identity) {},
			hmacKey:       strings.Repeat("x", 32),
			expectedError: notValid,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store, key, identity := bucketWithSnapshot(t)

			object := fake.objects[key]
			tc.change(t, &object, key, identity)
			fake.objects[key] = object

			err := store.restore(t.Context(), key, cmp.Or(tc.hmacKey, testHMACKey), []age.Identity{identity}, func(string) error {
				t.Error("bootstrap got a snapshot that no node has made")

				return nil
			})
			require.ErrorContains(t, err, tc.expectedError)
			requireNoFilesLeft(t)
		})
	}
}

func TestRestoreNeedsTheIdentity(t *testing.T) {
	_, store, key, _ := bucketWithSnapshot(t)

	other, err := age.GenerateX25519Identity()
	require.NoError(t, err)

	err = store.restore(t.Context(), key, testHMACKey, []age.Identity{other}, func(string) error {
		t.Error("bootstrap got a snapshot without the identity")

		return nil
	})
	require.ErrorContains(t, err, "opening encrypted snapshot")
	requireNoFilesLeft(t)
}

func TestDownloadStopsAtTheLimit(t *testing.T) {
	fake, store, key, _ := bucketWithSnapshot(t)
	size := int64(len(fake.objects[key].data))
	dir := t.TempDir()

	_, err := store.download(t.Context(), key, testHMACKey, dir, size)
	require.NoError(t, err)

	path, err := store.download(t.Context(), key, testHMACKey, dir, size-1)
	require.ErrorContains(t, err, "larger than")
	require.Empty(t, path)
}

// TestHMACFormat has a value from openssl, because a change of the format would make all earlier backups
// useless. The command is in the documentation of NewAuthenticator.
func TestHMACFormat(t *testing.T) {
	authenticator := NewAuthenticator(testHMACKey, "heimdall/a/b/c.db.age")

	_, err := io.WriteString(authenticator, "encrypted")
	require.NoError(t, err)
	require.Equal(t, "31a81a65801f253156b7796be4a156848d0087509c2ee6516dcf5880e19a1122", authenticator.HMAC())
}

func TestReadHMACKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")

	require.NoError(t, os.WriteFile(path, []byte(testHMACKey+"\n"), 0o600))

	key, err := readHMACKey(path)
	require.NoError(t, err)
	require.Equal(t, testHMACKey, key, "the line break does not belong to the key")

	require.NoError(t, os.WriteFile(path, []byte(testHMACKey[1:]+"\n"), 0o600))

	_, err = readHMACKey(path)
	require.ErrorContains(t, err, "at least 32 characters")
}

func TestRestoreRejectsUnsafeSourceBeforeAccess(t *testing.T) {
	for _, tc := range []struct{ source, endpoint string }{
		{"s3://bucket", "https://example.org"},
		{"s3://user@bucket/object", "https://example.org"},
		{"s3://bucket/object?query", "https://example.org"},
		{"s3://bucket/two%0Alines", "https://example.org"},
		{"s3://bucket/object", "http://example.org"},
		{"s3://bucket/object", "https://example.org/path"},
	} {
		t.Run(tc.source+" to "+tc.endpoint, func(t *testing.T) {
			err := Restore(t.Context(), RestoreOptions{Source: tc.source, Endpoint: tc.endpoint, Region: "region"}, func(string) error {
				t.Error("bootstrap ran with an unsafe source")

				return nil
			})
			require.ErrorContains(t, err, "specify")
		})
	}
}
