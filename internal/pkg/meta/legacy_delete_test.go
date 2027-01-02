// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package meta_test

import (
	"io"
	"os"
	"testing"

	"github.com/siderolabs/go-adv/adv/syslinux"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/pkg/meta"
	metaconsts "github.com/siderolabs/talos/pkg/machinery/meta"
)

func TestDeleteShadowedLegacyTag(t *testing.T) {
	t.Parallel()

	const tag = metaconsts.StagedUpgradeImageRef

	m, path, st := setupTest(t)
	ctx := t.Context()

	// an older installation stored the tag at the end of META
	writeLegacyTag(t, path, tag, "old")

	require.NoError(t, m.Reload(ctx))

	value, ok := m.ReadTag(tag)
	require.True(t, ok)
	require.Equal(t, "old", value)

	ok, err := m.SetTag(ctx, tag, "new")
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, m.Flush())

	ok, err = m.DeleteTag(ctx, tag)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, m.Flush())

	restarted, err := meta.New(ctx, st, meta.WithFixedPath(path))
	require.NoError(t, err)

	value, ok = restarted.ReadTag(tag)
	require.False(t, ok, "deleted upgrade image reappeared as %q", value)
}

func writeLegacyTag(t *testing.T, path string, tag uint8, value string) {
	t.Helper()

	legacy, err := syslinux.NewADV(nil)
	require.NoError(t, err)
	require.True(t, legacy.SetTag(tag, value))

	data, err := legacy.Bytes()
	require.NoError(t, err)

	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	require.NoError(t, err)

	_, err = f.Seek(-int64(len(data)), io.SeekEnd)
	require.NoError(t, err)

	_, err = f.Write(data)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}
