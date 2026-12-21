// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build linux

package mount

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// TestSafeUnmountBusyVolume covers a pod volume that stays busy after its pods are killed: a process
// which waits for an unreachable NFS server keeps a file open on it, so the unmount fails with EBUSY.
func TestSafeUnmountBusyVolume(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root for mount operations")
	}

	for _, test := range []struct {
		name     string
		lazy     bool
		detached bool
	}{
		{name: "detachable volume", lazy: true, detached: true},
		{name: "system volume", lazy: false, detached: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := t.TempDir()

			require.NoError(t, unix.Mount("busy", target, "tmpfs", 0, ""))
			t.Cleanup(func() { unix.Unmount(target, unix.MNT_DETACH) }) //nolint:errcheck

			holder, err := os.Create(filepath.Join(target, "held"))
			require.NoError(t, err)

			t.Cleanup(func() { holder.Close() }) //nolint:errcheck

			var messages []string

			printer := func(format string, args ...any) {
				messages = append(messages, fmt.Sprintf(format, args...))
				t.Logf(format, args...)
			}

			err = SafeUnmount(t.Context(), printer, target, false, test.lazy)

			if test.detached {
				require.NoError(t, err)
				assert.Contains(t, messages, fmt.Sprintf("lazily detaching %s", target))
			} else {
				require.ErrorIs(t, err, unix.EBUSY)
			}

			assert.Equal(t, !test.detached, isMountPoint(t, target))
		})
	}
}
