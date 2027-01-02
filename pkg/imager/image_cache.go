// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package imager

import (
	"context"
	"os"

	"github.com/siderolabs/gen/xerrors"

	"github.com/siderolabs/talos/internal/pkg/imagecache"
)

// extractImageCache puts the image cache of the profile into dir. The image and the ISO keep the modes
// of the files, and registryd reads them without being root.
func (i *Imager) extractImageCache(ctx context.Context, dir string, printf func(string, ...any)) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return xerrors.NewTaggedf[IOTag]("creating the directory for the image cache: %w", err)
	}

	if err := i.prof.Input.ImageCache.Extract(ctx, dir, i.prof.Arch, printf, nil); err != nil {
		return xerrors.NewTaggedf[DependencyTag]("extracting the image cache: %w", err)
	}

	if err := imagecache.MakeReadable(dir); err != nil {
		return xerrors.NewTaggedf[IOTag]("%w", err)
	}

	return nil
}
