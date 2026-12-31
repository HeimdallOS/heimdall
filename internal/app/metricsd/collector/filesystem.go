// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package collector

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/prometheus/procfs"
	"go.uber.org/zap"
	"golang.org/x/sys/unix"
)

// statfsTimeout is how long a filesystem has to answer.
const statfsTimeout = 2 * time.Second

var (
	// ignoredFilesystems have no size of their own, are images that are always full, or are on
	// another host. A request to a server that is gone never returns, and it can't be canceled.
	ignoredFilesystems = regexp.MustCompile(`^(autofs|binfmt_misc|bpf|cgroup2?|configfs|debugfs|devpts|devtmpfs|efivarfs|erofs|fusectl|hugetlbfs|iso9660|` +
		`mqueue|nsfs|overlay|proc|pstore|rpc_pipefs|securityfs|selinuxfs|squashfs|sysfs|tracefs|` +
		`9p|ceph|cifs|fuse|fuse\..+|nfs|nfs4|smb3)$`)

	// ignoredMountPoints belong to containers and pods. The kubelet reports the volumes of pods.
	ignoredMountPoints = regexp.MustCompile(`^/(dev|proc|sys|(system/)?run/containerd|var/lib/kubelet/(pods|plugins))($|/)`)

	// mountPointEscapes are the characters that the kernel writes as octal numbers.
	mountPointEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

	errStatfsTimeout = errors.New("mountpoint timeout")
)

func (c *Collector) collectFilesystems(e emitter) error {
	mounts, err := c.proc.GetMounts()
	if err != nil {
		return fmt.Errorf("listing the mounts: %w", err)
	}

	seen := map[[3]string]struct{}{}

	for _, mount := range mounts {
		// a bind mount shows a part of a filesystem that is mounted elsewhere
		if mount.Root != "/" || ignoredFilesystems.MatchString(mount.FSType) {
			continue
		}

		mountPoint := mountPointEscapes.Replace(mount.MountPoint)
		if ignoredMountPoints.MatchString(mountPoint) {
			continue
		}

		key := [3]string{mount.Source, mountPoint, mount.FSType}
		if _, ok := seen[key]; ok { // mounted over itself
			continue
		}

		seen[key] = struct{}{}

		c.collectFilesystem(e, mount, mountPoint)
	}

	return nil
}

func (c *Collector) collectFilesystem(e emitter, mount *procfs.MountInfo, mountPoint string) {
	stat, err := c.statfsWithTimeout(mountPoint)

	deviceError, failed := "", 0.0

	if err != nil {
		c.logger.Debug("failed to get the size of a filesystem", zap.String("mountpoint", mountPoint), zap.Error(err))

		deviceError, failed = err.Error(), 1
	}

	labels := []string{"device", mount.Source, "mountpoint", mountPoint, "fstype", mount.FSType, "device_error", deviceError}

	readOnly := 0.0
	if hasOption(mount.Options, "ro") || hasOption(mount.SuperOptions, "ro") {
		readOnly = 1
	}

	e.gauge("filesystem_device_error", "Whether the filesystem did not report its size.", failed, labels...)
	e.gauge("filesystem_readonly", "Whether the filesystem is read-only.", readOnly, labels...)

	if err != nil {
		return
	}

	blockSize := float64(stat.Bsize)

	e.gauge("filesystem_size_bytes", "Size of the filesystem.", float64(stat.Blocks)*blockSize, labels...)
	e.gauge("filesystem_free_bytes", "Free space of the filesystem.", float64(stat.Bfree)*blockSize, labels...)
	e.gauge("filesystem_avail_bytes", "Free space of the filesystem for users other than root.", float64(stat.Bavail)*blockSize, labels...)
	e.gauge("filesystem_files", "Number of inodes of the filesystem.", float64(stat.Files), labels...)
	e.gauge("filesystem_files_free", "Number of free inodes of the filesystem.", float64(stat.Ffree), labels...)

	major, minor, _ := strings.Cut(mount.MajorMinorVer, ":")

	e.gauge("filesystem_mount_info", "Device number of the filesystem. The value is always 1.", 1,
		"device", mount.Source, "major", major, "minor", minor, "mountpoint", mountPoint)
}

func hasOption(options map[string]string, name string) bool {
	_, ok := options[name]

	return ok
}

// statfsWithTimeout does not wait for a filesystem that hangs, for example on a broken disk.
//
// The call can't be canceled, so its goroutine and thread stay until it returns. Until then the
// mount point is not asked again, or every scrape would leave another thread behind.
func (c *Collector) statfsWithTimeout(mountPoint string) (unix.Statfs_t, error) {
	c.statfsMu.Lock()
	_, stuck := c.statfsStuck[mountPoint]
	c.statfsMu.Unlock()

	if stuck {
		return unix.Statfs_t{}, errStatfsTimeout
	}

	type result struct {
		stat unix.Statfs_t
		err  error
	}

	done := make(chan result, 1)

	go func() {
		var r result

		r.err = c.statfs(mountPoint, &r.stat)

		c.statfsMu.Lock()
		defer c.statfsMu.Unlock()

		delete(c.statfsStuck, mountPoint)

		done <- r
	}()

	timer := time.NewTimer(c.statfsTimeout)
	defer timer.Stop()

	select {
	case r := <-done:
		return r.stat, r.err
	case <-timer.C:
	}

	c.statfsMu.Lock()
	defer c.statfsMu.Unlock()

	select {
	case r := <-done: // it answered in the meantime
		return r.stat, r.err
	default:
		c.statfsStuck[mountPoint] = struct{}{}

		return unix.Statfs_t{}, errStatfsTimeout
	}
}
