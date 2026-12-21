// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cluster //nolint:testpackage // to test unexported helpers

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/provision"
)

// writeState creates a cluster state directory with a state file, as the provisioners do.
func writeState(t *testing.T, stateDir, name string) {
	t.Helper()

	dir := filepath.Join(stateDir, name)

	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, provision.StateFileName), nil, 0o644))
}

func TestResolveName(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		setup     func(t *testing.T, stateDir string)
		stateDir  func(t *testing.T) string
		nameGiven bool
		current   string
		expected  string
	}{
		{
			name:     "fresh machine uses the new default",
			expected: defaultClusterName,
		},
		{
			name:     "an existing talos-default cluster is found",
			setup:    func(t *testing.T, dir string) { writeState(t, dir, legacyClusterName) },
			expected: legacyClusterName,
		},
		{
			name: "the new default wins when both clusters exist",
			setup: func(t *testing.T, dir string) {
				writeState(t, dir, legacyClusterName)
				writeState(t, dir, defaultClusterName)
			},
			expected: defaultClusterName,
		},
		{
			name:     "a heimdallos-default cluster alone is used",
			setup:    func(t *testing.T, dir string) { writeState(t, dir, defaultClusterName) },
			expected: defaultClusterName,
		},
		{
			name:      "an explicit name is never replaced",
			setup:     func(t *testing.T, dir string) { writeState(t, dir, legacyClusterName) },
			nameGiven: true,
			current:   "mine",
			expected:  "mine",
		},
		{
			name:      "an explicit talos-default stays when nothing exists",
			nameGiven: true,
			current:   legacyClusterName,
			expected:  legacyClusterName,
		},
		{
			name: "a talos-default directory without a state file is ignored",
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, legacyClusterName), 0o755))
			},
			expected: defaultClusterName,
		},
		{
			name: "a state file that is a directory is ignored",
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, legacyClusterName, provision.StateFileName), 0o755))
			},
			expected: defaultClusterName,
		},
		{
			name:     "a missing state directory uses the new default",
			stateDir: func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing") },
			expected: defaultClusterName,
		},
		{
			name:     "an empty state directory is ignored, not read as the working directory",
			stateDir: func(*testing.T) string { return "" },
			expected: defaultClusterName,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			stateDir := t.TempDir()
			if tt.stateDir != nil {
				stateDir = tt.stateDir(t)
			}

			if tt.setup != nil {
				tt.setup(t, stateDir)
			}

			current := tt.current
			if current == "" {
				current = defaultClusterName
			}

			assert.Equal(t, tt.expected, resolveName(stateDir, current, tt.nameGiven))
		})
	}
}

// TestApplyLegacyName runs real cobra commands, so that the check for an explicit --name
// and the skip for create are tested against cobra's own flag handling.
//
//nolint:paralleltest // the test changes the package-level flags
func TestApplyLegacyName(t *testing.T) {
	for _, tt := range []struct {
		name           string
		args           []string
		remoteEndpoint string
		expectedName   string
		expectWarn     bool
	}{
		{
			name:         "show uses the existing talos-default cluster",
			args:         []string{"show"},
			expectedName: legacyClusterName,
			expectWarn:   true,
		},
		{
			name:         "an explicit --name is left alone",
			args:         []string{"show", "--name", "x"},
			expectedName: "x",
		},
		{
			name:         "an explicit --name talos-default is left alone without a warning",
			args:         []string{"show", "--name", legacyClusterName},
			expectedName: legacyClusterName,
		},
		{
			name:         "create never takes the old cluster",
			args:         []string{"create", "docker"},
			expectedName: defaultClusterName,
		},
		{
			name:           "a remote cluster ignores the local state",
			args:           []string{"show"},
			remoteEndpoint: "localhost:50000",
			expectedName:   defaultClusterName,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			saved := PersistentFlags

			t.Cleanup(func() { PersistentFlags = saved })

			PersistentFlags = CmdOps{StateDir: t.TempDir(), RemoteEndpoint: tt.remoteEndpoint}
			writeState(t, PersistentFlags.StateDir, legacyClusterName)

			var out bytes.Buffer

			run := func(cmd *cobra.Command, _ []string) error {
				applyLegacyName(cmd, &out)

				return nil
			}

			root := &cobra.Command{Use: "cluster"}
			root.PersistentFlags().StringVar(&PersistentFlags.ClusterName, "name", defaultClusterName, "")

			create := &cobra.Command{Use: "create"}
			create.AddCommand(&cobra.Command{Use: "docker", RunE: run})
			root.AddCommand(&cobra.Command{Use: "show", RunE: run}, create)

			root.SetArgs(tt.args)
			require.NoError(t, root.Execute())

			assert.Equal(t, tt.expectedName, PersistentFlags.ClusterName)

			if !tt.expectWarn {
				assert.Empty(t, out.String())

				return
			}

			warning := out.String()

			assert.True(t, strings.HasPrefix(warning, "WARNING: "), warning)
			assert.Contains(t, warning, legacyClusterName)
			assert.Contains(t, warning, defaultClusterName)
			assert.Equal(t, 1, strings.Count(warning, "\n"), warning)
		})
	}
}

// TestClusterCmdFindsLegacyCluster runs the real cluster command as a user would, so that
// the hook is tested with the real --name and --state flags. A probe subcommand stands in
// for show, which would need a running provisioner.
//
//nolint:paralleltest // the test changes the package-level flags and the cluster command
func TestClusterCmdFindsLegacyCluster(t *testing.T) {
	saved := PersistentFlags

	t.Cleanup(func() { PersistentFlags = saved })

	stateDir := t.TempDir()
	writeState(t, stateDir, legacyClusterName)

	var used string

	probe := &cobra.Command{
		Use: "probe",
		RunE: func(*cobra.Command, []string) error {
			used = PersistentFlags.ClusterName

			return nil
		},
	}

	Cmd.AddCommand(probe)
	t.Cleanup(func() { Cmd.RemoveCommand(probe) })

	Cmd.SetArgs([]string{"probe", "--state", stateDir})
	t.Cleanup(func() { Cmd.SetArgs(nil) })

	require.NoError(t, Cmd.Execute())

	assert.Equal(t, legacyClusterName, used)
}
