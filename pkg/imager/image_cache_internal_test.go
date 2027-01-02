// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package imager

import (
	"archive/tar"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/imager/profile"
)

// TestExtractImageCache has a cache which was built with the umask 077.
func TestExtractImageCache(t *testing.T) {
	t.Parallel()

	archive := filepath.Join(t.TempDir(), "cache.tar")

	out, err := os.Create(archive)
	require.NoError(t, err)

	w := tar.NewWriter(out)
	require.NoError(t, w.WriteHeader(&tar.Header{Name: "blob", Typeflag: tar.TypeDir, Mode: 0o700}))
	require.NoError(t, w.WriteHeader(&tar.Header{Name: "blob/sha256-1", Typeflag: tar.TypeReg, Mode: 0o600}))
	require.NoError(t, w.Close())
	require.NoError(t, out.Close())

	i := &Imager{prof: profile.Profile{Input: profile.Input{ImageCache: profile.ContainerAsset{TarballPath: archive}}}}
	dir := filepath.Join(t.TempDir(), "imagecache")

	require.NoError(t, i.extractImageCache(t.Context(), dir, t.Logf))

	for path, mode := range map[string]os.FileMode{"blob": 0o755, "blob/sha256-1": 0o644} {
		info, err := os.Stat(filepath.Join(dir, path))
		require.NoError(t, err)
		assert.Equal(t, mode, info.Mode().Perm(), path)
	}
}
