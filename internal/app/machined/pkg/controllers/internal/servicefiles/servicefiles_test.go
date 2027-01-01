// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package servicefiles_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/internal/servicefiles"
)

func TestDir(t *testing.T) {
	dir := servicefiles.Dir{Path: filepath.Join(t.TempDir(), "service"), Owner: -1}
	key, crt := filepath.Join(dir.Path, "tls.key"), filepath.Join(dir.Path, "tls.crt")

	require.NoError(t, dir.Write(servicefiles.File{Name: "tls.key", Contents: []byte("key-1")}, servicefiles.File{Name: "tls.crt", Contents: []byte("crt-1")}))

	info, err := os.Stat(dir.Path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())

	before, err := os.Stat(key)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o400), before.Mode().Perm())

	require.NoError(t, dir.Write(servicefiles.File{Name: "tls.key", Contents: []byte("key-1")}, servicefiles.File{Name: "tls.crt", Contents: []byte("crt-2")}))

	after, err := os.Stat(key)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "a file with the same contents was replaced")

	contents, err := os.ReadFile(crt)
	require.NoError(t, err)
	assert.Equal(t, "crt-2", string(contents))

	entries, err := os.ReadDir(dir.Path)
	require.NoError(t, err)
	assert.Len(t, entries, 2, "a temporary file is left")

	require.NoError(t, dir.Remove())
	assert.NoDirExists(t, dir.Path)
	require.NoError(t, dir.Remove())
}
