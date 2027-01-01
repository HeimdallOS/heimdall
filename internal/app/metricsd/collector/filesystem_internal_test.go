// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package collector

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"golang.org/x/sys/unix"
)

// filesystemMetrics has the names, labels and types that node-exporter v1.13.1 uses.
const filesystemMetrics = `
# HELP node_filesystem_avail_bytes Free space of the filesystem for users other than root.
# TYPE node_filesystem_avail_bytes gauge
node_filesystem_avail_bytes{device="/dev/vda4",device_error="",fstype="xfs",mountpoint="/system/state"} 8192
node_filesystem_avail_bytes{device="/dev/vda5",device_error="",fstype="xfs",mountpoint="/var"} 8192
node_filesystem_avail_bytes{device="/dev/vdb",device_error="",fstype="ext4",mountpoint="/var/mnt/my disk"} 8192
node_filesystem_avail_bytes{device="tmpfs",device_error="",fstype="tmpfs",mountpoint="/run"} 8192
# HELP node_filesystem_device_error Whether the filesystem did not report its size.
# TYPE node_filesystem_device_error gauge
node_filesystem_device_error{device="/dev/vda4",device_error="",fstype="xfs",mountpoint="/system/state"} 0
node_filesystem_device_error{device="/dev/vda5",device_error="",fstype="xfs",mountpoint="/var"} 0
node_filesystem_device_error{device="/dev/vdb",device_error="",fstype="ext4",mountpoint="/var/mnt/my disk"} 0
node_filesystem_device_error{device="/dev/vdc",device_error="input/output error",fstype="xfs",mountpoint="/var/mnt/broken"} 1
node_filesystem_device_error{device="tmpfs",device_error="",fstype="tmpfs",mountpoint="/run"} 0
# HELP node_filesystem_files Number of inodes of the filesystem.
# TYPE node_filesystem_files gauge
node_filesystem_files{device="/dev/vda4",device_error="",fstype="xfs",mountpoint="/system/state"} 50
node_filesystem_files{device="/dev/vda5",device_error="",fstype="xfs",mountpoint="/var"} 50
node_filesystem_files{device="/dev/vdb",device_error="",fstype="ext4",mountpoint="/var/mnt/my disk"} 50
node_filesystem_files{device="tmpfs",device_error="",fstype="tmpfs",mountpoint="/run"} 50
# HELP node_filesystem_files_free Number of free inodes of the filesystem.
# TYPE node_filesystem_files_free gauge
node_filesystem_files_free{device="/dev/vda4",device_error="",fstype="xfs",mountpoint="/system/state"} 40
node_filesystem_files_free{device="/dev/vda5",device_error="",fstype="xfs",mountpoint="/var"} 40
node_filesystem_files_free{device="/dev/vdb",device_error="",fstype="ext4",mountpoint="/var/mnt/my disk"} 40
node_filesystem_files_free{device="tmpfs",device_error="",fstype="tmpfs",mountpoint="/run"} 40
# HELP node_filesystem_free_bytes Free space of the filesystem.
# TYPE node_filesystem_free_bytes gauge
node_filesystem_free_bytes{device="/dev/vda4",device_error="",fstype="xfs",mountpoint="/system/state"} 12288
node_filesystem_free_bytes{device="/dev/vda5",device_error="",fstype="xfs",mountpoint="/var"} 12288
node_filesystem_free_bytes{device="/dev/vdb",device_error="",fstype="ext4",mountpoint="/var/mnt/my disk"} 12288
node_filesystem_free_bytes{device="tmpfs",device_error="",fstype="tmpfs",mountpoint="/run"} 12288
# HELP node_filesystem_mount_info Device number of the filesystem. The value is always 1.
# TYPE node_filesystem_mount_info gauge
node_filesystem_mount_info{device="/dev/vda4",major="254",minor="4",mountpoint="/system/state"} 1
node_filesystem_mount_info{device="/dev/vda5",major="254",minor="5",mountpoint="/var"} 1
node_filesystem_mount_info{device="/dev/vdb",major="254",minor="16",mountpoint="/var/mnt/my disk"} 1
node_filesystem_mount_info{device="tmpfs",major="0",minor="24",mountpoint="/run"} 1
# HELP node_filesystem_readonly Whether the filesystem is read-only.
# TYPE node_filesystem_readonly gauge
node_filesystem_readonly{device="/dev/vda4",device_error="",fstype="xfs",mountpoint="/system/state"} 0
node_filesystem_readonly{device="/dev/vda5",device_error="",fstype="xfs",mountpoint="/var"} 0
node_filesystem_readonly{device="/dev/vdb",device_error="",fstype="ext4",mountpoint="/var/mnt/my disk"} 1
node_filesystem_readonly{device="/dev/vdc",device_error="input/output error",fstype="xfs",mountpoint="/var/mnt/broken"} 0
node_filesystem_readonly{device="tmpfs",device_error="",fstype="tmpfs",mountpoint="/run"} 0
# HELP node_filesystem_size_bytes Size of the filesystem.
# TYPE node_filesystem_size_bytes gauge
node_filesystem_size_bytes{device="/dev/vda4",device_error="",fstype="xfs",mountpoint="/system/state"} 16384
node_filesystem_size_bytes{device="/dev/vda5",device_error="",fstype="xfs",mountpoint="/var"} 16384
node_filesystem_size_bytes{device="/dev/vdb",device_error="",fstype="ext4",mountpoint="/var/mnt/my disk"} 16384
node_filesystem_size_bytes{device="tmpfs",device_error="",fstype="tmpfs",mountpoint="/run"} 16384
`

// filesystemCollector collects nothing but the filesystems.
type filesystemCollector struct {
	*Collector
}

func (c filesystemCollector) Collect(ch chan<- prometheus.Metric) {
	c.collectFilesystems(emitter{ch: ch, namespace: "node_"}) //nolint:errcheck
}

func newFilesystemCollector(t *testing.T, statfs func(string, *unix.Statfs_t) error) *Collector {
	t.Helper()

	c, err := New(Options{ProcPath: "testdata/proc", SysPath: "testdata/sys"}, zaptest.NewLogger(t))
	require.NoError(t, err)

	c.statfs = statfs

	return c
}

func TestFilesystems(t *testing.T) {
	var (
		mu    sync.Mutex
		asked []string
	)

	c := newFilesystemCollector(t, func(path string, stat *unix.Statfs_t) error {
		mu.Lock()
		defer mu.Unlock()

		asked = append(asked, path)

		if path == "/var/mnt/broken" {
			return unix.EIO
		}

		*stat = unix.Statfs_t{Bsize: 4096, Blocks: 4, Bfree: 3, Bavail: 2, Files: 50, Ffree: 40}

		return nil
	})

	require.NoError(t, testutil.CollectAndCompare(filesystemCollector{c}, strings.NewReader(filesystemMetrics)))

	slices.Sort(asked)

	// the network share is not asked at all
	assert.Equal(t, []string{"/run", "/system/state", "/var", "/var/mnt/broken", "/var/mnt/my disk"}, asked)
}

// TestHungFilesystem checks that a filesystem that hangs delays one scrape and holds one thread.
func TestHungFilesystem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32

		release := make(chan struct{})

		c := newFilesystemCollector(t, func(string, *unix.Statfs_t) error {
			calls.Add(1)

			<-release

			return nil
		})

		start := time.Now()

		_, err := c.statfsWithTimeout("/var")
		require.ErrorIs(t, err, errStatfsTimeout)
		assert.Equal(t, statfsTimeout, time.Since(start))

		_, err = c.statfsWithTimeout("/var")
		require.ErrorIs(t, err, errStatfsTimeout)
		assert.Equal(t, statfsTimeout, time.Since(start), "the second call does not wait")
		assert.EqualValues(t, 1, calls.Load())

		close(release)
		synctest.Wait()

		_, err = c.statfsWithTimeout("/var")
		require.NoError(t, err)
		assert.EqualValues(t, 2, calls.Load())
	})
}
