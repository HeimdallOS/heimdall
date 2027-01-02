// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package imagecache_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/pkg/imagecache"
)

func TestMakeReadable(t *testing.T) {
	t.Parallel()

	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.WriteFile(outside, nil, 0o600))

	root := t.TempDir()
	blobs := filepath.Join(root, "blob")
	closed := filepath.Join(blobs, "closed")
	open := filepath.Join(blobs, "open")

	require.NoError(t, os.Mkdir(blobs, 0o700))
	require.NoError(t, os.WriteFile(closed, nil, 0o600))
	require.NoError(t, os.WriteFile(open, nil, 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(blobs, "link")))

	require.NoError(t, imagecache.MakeReadable(root))

	for path, mode := range map[string]os.FileMode{
		root:    0o755,
		blobs:   0o755,
		closed:  0o644,
		open:    0o644,
		outside: 0o600, // a link must not open a file which is not in the cache
	} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, mode, info.Mode().Perm(), path)
	}
}

func TestMakeReadableInterrupted(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root can read every directory")
	}

	root := t.TempDir()
	unreadable := filepath.Join(root, "unreadable")

	require.NoError(t, os.Mkdir(unreadable, 0o000))
	require.NoError(t, os.Chmod(root, 0o700))

	require.ErrorIs(t, imagecache.MakeReadable(root), os.ErrPermission)

	info, err := os.Stat(root)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "the cache must not look finished")
}

func TestMakeReadableMissing(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")

	err := imagecache.MakeReadable(missing)
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.ErrorContains(t, err, missing)
}
