// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSaveNewTalosCA(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name        string
		talosconfig string
		path        string

		expected string
	}{
		{
			name:        "next to the talosconfig",
			talosconfig: "talosconfig",
			expected:    "talos-ca.crt",
		},
		{
			name:        "the directory of the talosconfig does not exist yet",
			talosconfig: "new/dir/talosconfig",
			expected:    "new/dir/talos-ca.crt",
		},
		{
			name:        "another path, the directory does not exist yet",
			talosconfig: "talosconfig",
			path:        "ca/new.crt",
			expected:    "ca/new.crt",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()

			path := test.path
			if path != "" {
				path = filepath.Join(dir, path)
			}

			require.NoError(t, saveNewTalosCA(filepath.Join(dir, test.talosconfig), path, []byte("certificate")))

			saved, err := os.ReadFile(filepath.Join(dir, test.expected))
			require.NoError(t, err)
			assert.Equal(t, "certificate", string(saved))
		})
	}
}

func TestSaveNewTalosCAFails(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	assert.ErrorContains(t, saveNewTalosCA(filepath.Join(file, "talosconfig"), "", nil), "error creating the directory")
}
