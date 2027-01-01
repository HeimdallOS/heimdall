// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package backup

import "time"

// Exported wrappers for internal functions, available only in tests.

// FormatKeyTimestamp wraps formatKeyTimestamp for testing.
var FormatKeyTimestamp = formatKeyTimestamp

// BuildS3Key wraps buildS3Key for testing.
var BuildS3Key = buildS3Key

// ExtractKeyTimestamp wraps extractKeyTimestamp for testing.
var ExtractKeyTimestamp = extractKeyTimestamp

// SanitizeError wraps sanitizeError for testing.
var SanitizeError = sanitizeError

// FormatKeyTimestampFunc is the type alias for the function.
type FormatKeyTimestampFunc = func(time.Time) string
