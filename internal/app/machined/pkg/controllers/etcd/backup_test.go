// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
	"go.uber.org/zap"

	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/ctest"
	etcdctrl "github.com/siderolabs/talos/internal/app/machined/pkg/controllers/etcd"
	configconfig "github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	blockcfg "github.com/siderolabs/talos/pkg/machinery/config/types/block"
	etcdcfg "github.com/siderolabs/talos/pkg/machinery/config/types/etcd"
	"github.com/siderolabs/talos/pkg/machinery/config/types/v1alpha1"
	"github.com/siderolabs/talos/pkg/machinery/resources/block"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
)

const (
	backupMountID = "etcd.BackupController-/var/lib"
	testHMACKey   = "0123456789abcdef0123456789abcdef"
)

type backupCall struct {
	spec   *etcdctrl.BackupSpec
	varLib string
	// result ends the backup. The backup also ends when its context does.
	result chan error
}

type BackupSuite struct {
	ctest.DefaultSuite

	calls   chan backupCall
	stopped chan struct{}
}

// backup stands in for a real backup. The next one is due after 50 milliseconds.
func (suite *BackupSuite) backup(ctx context.Context, _ *zap.Logger, spec *etcdctrl.BackupSpec, varLib string) (time.Duration, error) {
	call := backupCall{spec: spec, varLib: varLib, result: make(chan error)}

	select {
	case suite.calls <- call:
	case <-ctx.Done():
		return 0, ctx.Err()
	}

	select {
	case err := <-call.result:
		return 50 * time.Millisecond, err
	case <-ctx.Done():
		suite.stopped <- struct{}{}

		return 0, ctx.Err()
	}
}

func (suite *BackupSuite) nextCall() backupCall {
	select {
	case call := <-suite.calls:
		return call
	case <-time.After(5 * time.Second):
		suite.FailNow("the backup did not start")

		return backupCall{}
	}
}

func (suite *BackupSuite) assertStopped() {
	select {
	case <-suite.stopped:
	case <-time.After(5 * time.Second):
		suite.FailNow("the backup did not stop")
	}
}

func backupConfig(machineType string, keep int) *config.MachineConfig {
	backup := &etcdcfg.BackupConfigV1Alpha1{BackupInterval: time.Hour, BackupCredentialsSecret: "s3", BackupKeep: keep}

	return machineConfig(machineType, backup, credentialsVolume("s3", true))
}

func machineConfig(machineType string, documents ...configconfig.Document) *config.MachineConfig {
	v1alpha1Config := &v1alpha1.Config{
		MachineConfig: &v1alpha1.MachineConfig{MachineType: machineType, MachineEnv: v1alpha1.Env{"https_proxy": "http://proxy", "no_proxy": "*", "a": "b"}},
		ClusterConfig: &v1alpha1.ClusterConfig{ClusterID: "cluster"},
	}

	cfg, err := container.New(append([]configconfig.Document{v1alpha1Config}, documents...)...)
	if err != nil {
		panic(err)
	}

	return config.NewMachineConfig(cfg)
}

func credentialsVolume(name string, secret bool) *blockcfg.InlineDataVolumeConfigV1Alpha1 {
	volume := blockcfg.NewInlineDataVolumeConfigV1Alpha1()
	volume.MetaName = name
	volume.SecretConfig = secret
	volume.FilesConfig = map[string]blockcfg.InlineDataVolumeFileV1Alpha1{
		"accessKeyID":     {FileContents: "id\n"},
		"secretAccessKey": {FileContents: "secret"},
		"hmacKey":         {FileContents: testHMACKey + "\n"},
	}

	return volume
}

func (suite *BackupSuite) replaceConfig(cfg *config.MachineConfig) {
	current, err := suite.State().Get(suite.Ctx(), cfg.Metadata())
	suite.Require().NoError(err)

	cfg.Metadata().SetVersion(current.Metadata().Version())
	suite.Update(cfg)
}

func (suite *BackupSuite) mount() *block.VolumeMountStatus {
	ctest.AssertResource(suite, backupMountID, func(request *block.VolumeMountRequest, asrt *assert.Assertions) {
		asrt.Equal("/var/lib", request.TypedSpec().VolumeID)
	})

	status := block.NewVolumeMountStatus(block.NamespaceName, backupMountID)
	status.TypedSpec().Target = "/mounted"
	suite.Create(status)

	return status
}

func (suite *BackupSuite) TestSchedule() {
	suite.Create(backupConfig("controlplane", 3))
	suite.mount()

	first := suite.nextCall()
	suite.Equal("/mounted", first.varLib)
	suite.Equal("cluster", first.spec.ClusterID)
	suite.Equal(configconfig.EtcdBackupSecrets{AccessKeyID: "id", SecretAccessKey: "secret", HMACKey: testHMACKey}, first.spec.Secrets)
	suite.Contains(first.spec.Environment, "https_proxy=http://proxy")

	// the next one starts when it is due
	first.result <- nil

	second := suite.nextCall()

	// an unrelated change leaves a running backup alone
	unrelated := backupConfig("controlplane", 3)
	unrelated.Metadata().Labels().Set("changed", "")
	suite.replaceConfig(unrelated)

	second.result <- nil

	// new settings replace a running backup
	third := suite.nextCall()
	suite.Equal(3, third.spec.Keep)
	suite.replaceConfig(backupConfig("controlplane", 5))
	suite.assertStopped()
	suite.Equal(5, suite.nextCall().spec.Keep)
}

// After a failure, the next attempt waits for about a minute.
func (suite *BackupSuite) TestEventsDoNotEndThePause() {
	suite.Create(backupConfig("controlplane", 3))

	status := suite.mount()
	suite.nextCall().result <- errors.New("no route to host")

	// the controller has dealt with an event when the finalizer is back
	event := func() {
		suite.Require().NoError(suite.State().RemoveFinalizer(suite.Ctx(), status.Metadata(), "etcd.BackupController"))

		_, err := suite.State().WatchFor(suite.Ctx(), status.Metadata(), state.WithCondition(func(r resource.Resource) (bool, error) {
			return r.Metadata().Finalizers().Has("etcd.BackupController"), nil
		}))
		suite.Require().NoError(err)
	}

	unrelated := backupConfig("controlplane", 3)
	unrelated.Metadata().Labels().Set("changed", "")
	suite.replaceConfig(unrelated)

	for range 3 {
		event()
	}

	select {
	case <-suite.calls:
		suite.Fail("an event started a backup in the pause after a failure")
	case <-time.After(300 * time.Millisecond):
	}

	// other settings may be the fix, so they do not have to wait
	suite.replaceConfig(backupConfig("controlplane", 5))
	suite.Equal(5, suite.nextCall().spec.Keep)
}

func (suite *BackupSuite) TestVolumeTeardownStopsBackup() {
	suite.Create(backupConfig("controlplane", 3))

	status := suite.mount()
	suite.nextCall()

	ctest.AssertResource(suite, backupMountID, func(status *block.VolumeMountStatus, asrt *assert.Assertions) {
		asrt.True(status.Metadata().Finalizers().Has("etcd.BackupController"))
	})

	_, err := suite.State().Teardown(suite.Ctx(), status.Metadata())
	suite.Require().NoError(err)
	suite.assertStopped()

	_, err = suite.State().WatchFor(suite.Ctx(), status.Metadata(), state.WithFinalizerEmpty())
	suite.Require().NoError(err)
}

func (suite *BackupSuite) TestRemovedConfigReleasesVolume() {
	suite.Create(backupConfig("controlplane", 3))
	suite.mount()
	suite.nextCall()

	suite.replaceConfig(machineConfig("controlplane"))
	suite.assertStopped()
	ctest.AssertNoResource[*block.VolumeMountRequest](suite, backupMountID)
}

func (suite *BackupSuite) TestWorkerTakesNoBackups() {
	suite.Create(backupConfig("worker", 3))

	time.Sleep(200 * time.Millisecond)
	ctest.AssertNoResource[*block.VolumeMountRequest](suite, backupMountID)
}

func TestBackupSuite(t *testing.T) {
	t.Parallel()

	s := &BackupSuite{}

	s.DefaultSuite = ctest.DefaultSuite{
		Timeout: 15 * time.Second,
		AfterSetup: func(suite *ctest.DefaultSuite) {
			s.calls = make(chan backupCall)
			s.stopped = make(chan struct{}, 10)

			suite.Require().NoError(suite.Runtime().RegisterController(&etcdctrl.BackupController{Backup: s.backup}))
		},
	}

	suite.Run(t, s)
}
