// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package registry_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/app/machined/pkg/system/services/registry"
)

func TestMultiPathFS(t *testing.T) {
	t.Parallel()

	full, empty, missing := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "missing")
	require.NoError(t, os.WriteFile(filepath.Join(full, "blob"), []byte("image"), 0o600))

	// opening a file below a file fails, also for root
	broken := filepath.Join(full, "blob")

	for _, tc := range []struct {
		name     string
		roots    []string
		found    bool
		notExist bool
	}{
		{name: "in the last root", roots: []string{missing, broken, empty, full}, found: true},
		{name: "in no root", roots: []string{missing, empty}, notExist: true},
		{name: "without roots", notExist: true},
		{name: "one root can't be read", roots: []string{broken, empty}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := registry.NewMultiPathFS(slices.Values(tc.roots))

			info, err := files.Stat("blob")
			assert.Equal(t, tc.notExist, errors.Is(err, fs.ErrNotExist), "%v", err)

			file, openErr := files.Open("blob")
			assert.Equal(t, tc.notExist, errors.Is(openErr, fs.ErrNotExist), "%v", openErr)

			if !tc.found {
				require.Error(t, err)
				require.Error(t, openErr)

				return
			}

			require.NoError(t, err)
			require.NoError(t, openErr)
			require.NoError(t, file.Close())
			assert.EqualValues(t, len("image"), info.Size())
		})
	}
}
