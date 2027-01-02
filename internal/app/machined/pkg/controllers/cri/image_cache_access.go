// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cri

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"go.uber.org/zap"

	"github.com/siderolabs/talos/internal/pkg/imagecache"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/block"
)

const (
	// imageCacheDiskMode is the mode of the root of the disk cache. The cache can hold private images,
	// so only registryd may open it, which has a group of its own.
	imageCacheDiskMode = 0o750

	// Without a limit, a disk which cannot be written would keep the node from pulling any image.
	defaultDiskCacheTimeout = time.Minute
	diskCacheRetryInterval  = 5 * time.Second
)

// diskCacheWait is the wait for a disk cache which registryd cannot read yet.
type diskCacheWait struct {
	deadline time.Time
	retry    <-chan time.Time
}

// openDiskCache lets registryd read the disk cache, and reports whether it can.
//
// It could not read a cache written by a version where machined served it as root, or by somebody
// with a strict umask. To change that, the volume has to be mounted read-write.
func (ctrl *ImageCacheConfigController) openDiskCache(ctx context.Context, r controller.Reader, logger *zap.Logger) (open bool, err error) {
	mountStatus, err := safe.ReaderGetByID[*block.VolumeMountStatus](ctx, r, ctrl.Name()+"-"+VolumeImageCacheDISK)

	switch {
	case state.IsNotFoundError(err):
		return true, nil // nothing to open yet
	case err != nil:
		return false, fmt.Errorf("reading the mount status of volume %q: %w", VolumeImageCacheDISK, err)
	case mountStatus.Metadata().Phase() == resource.PhaseTearingDown:
		return true, nil
	}

	root := mountStatus.TypedSpec().Target

	open, err = registrydCanRead(root)
	if err == nil && !open && !mountStatus.TypedSpec().ReadOnly {
		open, err = makeDiskCacheReadable(root)
	}

	if err != nil {
		logger.Warn("registryd can't read the image cache on the disk", zap.String("volume", VolumeImageCacheDISK), zap.Error(err))
	}

	return open, nil
}

// waitForDiskCache reports whether to wait until registryd can read the disk cache. After a while the
// node goes on without it, and pulls the images from the ISO cache or over the network.
func (ctrl *ImageCacheConfigController) waitForDiskCache(logger *zap.Logger) bool {
	wait := &ctrl.diskCacheWait

	if wait.deadline.IsZero() {
		wait.deadline = time.Now().Add(cmp.Or(ctrl.DiskCacheTimeout, defaultDiskCacheTimeout))
	}

	if left := time.Until(wait.deadline); left > 0 {
		wait.retry = time.After(min(left, diskCacheRetryInterval))

		return true
	}

	if wait.retry != nil {
		logger.Warn(
			"going on without the image cache on the disk, because registryd can't read it and the volume can't be changed; "+
				"check the disk for errors",
			zap.String("volume", VolumeImageCacheDISK),
		)

		wait.retry = nil
	}

	return false
}

// makeDiskCacheReadable opens the files of a cache which is mounted read-write. The mount controller
// has opened its root by then.
func makeDiskCacheReadable(root string) (bool, error) {
	for _, dir := range imageCacheDirectories(root) {
		if err := imagecache.MakeReadable(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, fmt.Errorf("opening the image cache for registryd: %w", err)
		}
	}

	return registrydCanRead(root)
}

// registrydCanRead looks at the directories only, because all files of a cache have the same umask.
func registrydCanRead(root string) (bool, error) {
	for _, dir := range append(imageCacheDirectories(root), root) {
		info, err := os.Stat(dir)

		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue // the cache is empty, or was unmounted in the meantime
		case err != nil:
			return false, fmt.Errorf("reading the mode of the image cache: %w", err)
		case !registrydCanOpen(info):
			return false, nil
		}
	}

	return true, nil
}

func imageCacheDirectories(root string) []string {
	return []string{filepath.Join(root, "blob"), filepath.Join(root, "manifests")}
}

func registrydCanOpen(dir fs.FileInfo) bool {
	const (
		group  = 0o050
		others = 0o005
	)

	if dir.Mode()&others == others {
		return true
	}

	stat, ok := dir.Sys().(*syscall.Stat_t)

	return ok && stat.Gid == constants.RegistrydUserID && dir.Mode()&group == group
}
