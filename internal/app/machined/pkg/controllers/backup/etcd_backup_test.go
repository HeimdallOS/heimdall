// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package backup

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestFormatKeyTimestamp(t *testing.T) {
	ts := time.Date(2025, 7, 14, 6, 0, 0, 0, time.UTC)
	got := formatKeyTimestamp(ts)

	// Must not contain colons (invalid in Kubernetes names) or uppercase T.
	assert.NotContains(t, got, ":")
	assert.NotContains(t, got, "T")
	assert.Equal(t, "2025-07-14t06-00-00z", got)
}

func TestBuildS3Key(t *testing.T) {
	ts := time.Date(2025, 7, 14, 6, 0, 0, 0, time.UTC)
	keyTs := formatKeyTimestamp(ts)

	key := buildS3Key("heimdall/prod/", "node-abc123", ts, keyTs, "abc123")

	assert.Equal(t, "heimdall/prod/node-abc123/2025/07/14/2025-07-14t06-00-00z-abc123.etcd.snapshot", key)
}

func TestExtractKeyTimestamp(t *testing.T) {
	key := "heimdall/prod/node-abc/2025/07/14/2025-07-14t06-00-00z-abc123.etcd.snapshot"
	ts := extractKeyTimestamp(key)

	assert.Equal(t, "2025-07-14t06-00-00z", ts)
}

func TestSanitizeError(t *testing.T) {
	err := &fakeError{msg: "RequestError: send request failed caused by: Post https://s3.amazonaws.com/bucket: dial tcp: timeout"}

	sanitized := sanitizeError(err)

	assert.NotContains(t, sanitized, "s3.amazonaws.com")
	assert.Contains(t, sanitized, "<endpoint>")
}

func TestSanitizeErrorNoURL(t *testing.T) {
	err := &fakeError{msg: "access denied"}
	assert.Equal(t, "access denied", sanitizeError(err))
}

type fakeError struct{ msg string }

func (e *fakeError) Error() string { return e.msg }
