// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package registryd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRoots(t *testing.T) {
	t.Parallel()

	roots, err := parseRoots([]string{"--root=/disk", "--root=/iso/imagecache"})
	require.NoError(t, err)
	assert.Equal(t, []string{"/disk", "/iso/imagecache"}, roots, "the order decides which copy of a file is served")

	_, err = parseRoots(nil)
	require.EqualError(t, err, "registryd needs at least one --root")

	_, err = parseRoots([]string{"--listen=0.0.0.0:80"})
	require.ErrorContains(t, err, "reading the arguments: flag provided but not defined")
}
