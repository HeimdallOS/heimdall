// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cri_test

import (
	"os"
	"path/filepath"

	"github.com/stretchr/testify/assert"

	crictrl "github.com/siderolabs/talos/internal/app/machined/pkg/controllers/cri"
	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/ctest"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	cricfg "github.com/siderolabs/talos/pkg/machinery/config/types/cri"
	"github.com/siderolabs/talos/pkg/machinery/resources/block"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/cri"
)

// TestOpensClosedDiskCache starts with a disk cache which only its owner can read, mounted read-only.
func (suite *ImageCacheConfigSuite) TestOpensClosedDiskCache() {
	root, image := suite.closedDiskCache()
	mount := suite.mountDiskCache(root)
	request := mount.Metadata().ID()

	// it takes a writable mount to open the cache, and registryd has to wait for it
	suite.assertReadOnly(request, false)
	suite.Assert().False(suite.serviceRunner.IsServiceRunning())
	suite.assertImageCache(cri.ImageCacheStatusPreparing, cri.ImageCacheCopyStatusPending)

	mount.TypedSpec().ReadOnly = false
	suite.Require().NoError(suite.State().Update(suite.Ctx(), mount))

	suite.assertImageCache(cri.ImageCacheStatusPreparing, cri.ImageCacheCopyStatusSkipped, root)
	suite.assertReadOnly(request, true)

	info, err := os.Stat(image)
	suite.Require().NoError(err)
	suite.Assert().Equal(os.FileMode(0o644), info.Mode().Perm())
}

// TestGoesOnWithoutClosedDiskCache has a disk which cannot be mounted read-write.
func (suite *ImpatientImageCacheConfigSuite) TestGoesOnWithoutClosedDiskCache() {
	root, _ := suite.closedDiskCache()
	mount := suite.mountDiskCache(root)

	suite.assertImageCache(cri.ImageCacheStatusDisabled, cri.ImageCacheCopyStatusSkipped)
	suite.assertReadOnly(mount.Metadata().ID(), false)

	// the disk works again
	mount.TypedSpec().ReadOnly = false
	suite.Require().NoError(suite.State().Update(suite.Ctx(), mount))

	suite.assertImageCache(cri.ImageCacheStatusPreparing, cri.ImageCacheCopyStatusSkipped, root)
}

// TestLeavesReadableDiskCacheAlone starts with a disk cache as it comes in a disk image.
func (suite *ImageCacheConfigSuite) TestLeavesReadableDiskCacheAlone() {
	root := suite.T().TempDir()
	suite.Require().NoError(os.Chmod(root, 0o755))

	mount := suite.mountDiskCache(root)

	suite.assertImageCache(cri.ImageCacheStatusPreparing, cri.ImageCacheCopyStatusSkipped, root)
	suite.assertReadOnly(mount.Metadata().ID(), true)

	info, err := os.Stat(root)
	suite.Require().NoError(err)
	suite.Assert().Equal(os.FileMode(0o755), info.Mode().Perm())
}

// closedDiskCache returns the root of a cache built with a strict umask, and a file in it. The mount
// controller gives the root to registryd, which this test stands in for.
func (suite *imageCacheFixture) closedDiskCache() (root, image string) {
	root = suite.T().TempDir()
	image = filepath.Join(root, "blob", "sha256-1")

	suite.Require().NoError(os.Chmod(root, 0o755))
	suite.Require().NoError(os.Mkdir(filepath.Dir(image), 0o700))
	suite.Require().NoError(os.WriteFile(image, nil, 0o600))

	return root, image
}

// mountDiskCache enables the image cache on a node which has it on the disk only, mounted read-only.
func (suite *imageCacheFixture) mountDiskCache(root string) *block.VolumeMountStatus {
	iso := block.NewVolumeStatus(block.NamespaceName, crictrl.VolumeImageCacheISO)
	iso.TypedSpec().Phase = block.VolumePhaseMissing
	suite.Require().NoError(suite.State().Create(suite.Ctx(), iso))

	disk := block.NewVolumeStatus(block.NamespaceName, crictrl.VolumeImageCacheDISK)
	disk.TypedSpec().Phase = block.VolumePhaseReady
	suite.Require().NoError(suite.State().Create(suite.Ctx(), disk))

	mount := block.NewVolumeMountStatus(
		block.NamespaceName,
		(&crictrl.ImageCacheConfigController{}).Name()+"-"+crictrl.VolumeImageCacheDISK,
	)
	mount.TypedSpec().ReadOnly = true
	mount.TypedSpec().Target = root
	suite.Require().NoError(suite.State().Create(suite.Ctx(), mount))

	imageCache := cricfg.NewImageCacheConfigV1Alpha1()
	imageCache.LocalConfig.ConfigEnabled = new(true)
	suite.Require().NoError(suite.State().Create(suite.Ctx(), config.NewMachineConfig(must(container.New(imageCache)))))

	return mount
}

func (suite *imageCacheFixture) assertReadOnly(request string, readOnly bool) {
	ctest.AssertResource(suite, request, func(r *block.VolumeMountRequest, asrt *assert.Assertions) {
		asrt.Equal(readOnly, r.TypedSpec().ReadOnly)
	})
}

func (suite *imageCacheFixture) assertImageCache(status cri.ImageCacheStatus, copyStatus cri.ImageCacheCopyStatus, roots ...string) {
	ctest.AssertResource(suite, cri.ImageCacheConfigID, func(r *cri.ImageCacheConfig, asrt *assert.Assertions) {
		asrt.Equal(status, r.TypedSpec().Status)
		asrt.Equal(copyStatus, r.TypedSpec().CopyStatus)
		asrt.ElementsMatch(roots, r.TypedSpec().Roots)
	})
}
