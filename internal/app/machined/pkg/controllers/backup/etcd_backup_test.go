// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package backup_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/backup"
)

func TestFormatKeyTimestamp(t *testing.T) {
	ts := time.Date(2025, 7, 14, 6, 0, 0, 0, time.UTC)
	got := backup.FormatKeyTimestamp(ts)

	// Must not contain colons (invalid in Kubernetes names) or uppercase letters.
	assert.NotContains(t, got, ":")
	assert.NotContains(t, got, "T")
	assert.NotContains(t, got, "Z")
	assert.Equal(t, "2025-07-14t06-00-00z", got)
}

func TestBuildS3Key(t *testing.T) {
	ts := time.Date(2025, 7, 14, 6, 0, 0, 0, time.UTC)
	keyTs := backup.FormatKeyTimestamp(ts)

	key := backup.BuildS3Key("heimdall/prod/", "node-abc123", ts, keyTs, "abc123")

	assert.Equal(t, "heimdall/prod/node-abc123/2025/07/14/2025-07-14t06-00-00z-abc123.etcd.snapshot", key)
}

func TestExtractKeyTimestamp(t *testing.T) {
	key := "heimdall/prod/node-abc/2025/07/14/2025-07-14t06-00-00z-abc123.etcd.snapshot"
	ts := backup.ExtractKeyTimestamp(key)

	assert.Equal(t, "2025-07-14t06-00-00z", ts)
}

func TestSanitizeErrorHTTPS(t *testing.T) {
	err := &fakeError{msg: "RequestError: send request failed caused by: Post https://s3.amazonaws.com/bucket: dial tcp: timeout"}

	sanitized := backup.SanitizeError(err)

	assert.NotContains(t, sanitized, "s3.amazonaws.com")
	assert.Contains(t, sanitized, "<endpoint>")
}

func TestSanitizeErrorQuotedURL(t *testing.T) {
	// AWS SDK v2 often quotes URLs in error messages.
	err := &fakeError{msg: `RequestError: send request failed: Post "https://minio.example.com/bucket": context deadline exceeded`}

	sanitized := backup.SanitizeError(err)

	assert.NotContains(t, sanitized, "minio.example.com")
	assert.Contains(t, sanitized, "<endpoint>")
}

func TestSanitizeErrorNoURL(t *testing.T) {
	err := &fakeError{msg: "access denied"}
	assert.Equal(t, "access denied", backup.SanitizeError(err))
}

type fakeError struct{ msg string }

func (e *fakeError) Error() string { return e.msg }
