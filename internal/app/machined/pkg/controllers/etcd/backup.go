// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/cenkalti/backoff/v7"
	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/siderolabs/gen/optional"
	"go.etcd.io/etcd/client/v3/concurrency"
	"go.uber.org/zap"

	"github.com/siderolabs/talos/internal/app/machined/pkg/automaton/blockautomaton"
	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/pkg/machinery/resources/block"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
)

const (
	backupVolumeID = "/var/lib"
	// A failed backup starts again after about a minute, then after longer and longer pauses.
	backupFirstRetry = time.Minute
	backupLastRetry  = time.Hour
	backupLockRetry  = time.Minute
)

// BackupController takes an encrypted etcd snapshot at every interval of the EtcdBackupConfig document.
//
// machined takes the snapshot and encrypts it. The upload runs in a process of its own, see
// internal/app/etcdbackup. The controller keeps /var/lib mounted while backups are configured, and
// stops a running backup before it lets the volume go.
type BackupController struct {
	Logging runtime.LoggingManager

	// Backup replaces the backup in tests. It returns the time until the next one is due, or
	// concurrency.ErrLocked if another control plane node is taking the backup.
	Backup func(ctx context.Context, logger *zap.Logger, spec *BackupSpec, varLib string) (time.Duration, error)

	job   *backupJob
	pause *backupPause
	retry *backoff.ExponentialBackOff
}

// Name implements controller.Controller interface.
func (ctrl *BackupController) Name() string {
	return "etcd.BackupController"
}

// Inputs implements controller.Controller interface.
func (ctrl *BackupController) Inputs() []controller.Input {
	return []controller.Input{
		{
			Namespace: config.NamespaceName,
			Type:      config.MachineConfigType,
			ID:        optional.Some(config.ActiveID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: block.NamespaceName,
			Type:      block.VolumeMountStatusType,
			ID:        optional.Some(ctrl.mountID()),
			Kind:      controller.InputStrong,
		},
		{
			// wakes the controller up when the volume mount request that it tears down can be destroyed
			Namespace: block.NamespaceName,
			Type:      block.VolumeMountRequestType,
			Kind:      controller.InputDestroyReady,
		},
	}
}

// Outputs implements controller.Controller interface.
func (ctrl *BackupController) Outputs() []controller.Output {
	return []controller.Output{
		{
			Type: block.VolumeMountRequestType,
			Kind: controller.OutputShared,
		},
	}
}

func (ctrl *BackupController) mountID() resource.ID {
	return blockautomaton.MountID(ctrl.Name(), backupVolumeID)
}

// Run implements controller.Controller interface.
func (ctrl *BackupController) Run(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	if ctrl.Backup == nil {
		ctrl.Backup = ctrl.backup
	}

	if ctrl.retry == nil {
		ctrl.retry = backoff.NewExponentialBackOff()
		ctrl.retry.InitialInterval = backupFirstRetry
	}

	defer ctrl.stopJob()

	next := time.NewTimer(0)
	defer next.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.EventCh():
		case <-next.C:
		case result := <-ctrl.jobDone():
			ctrl.pause = &backupPause{spec: ctrl.job.spec, end: time.Now().Add(ctrl.nextStart(logger, result))}
			ctrl.job = nil
		}

		if ctrl.pause != nil && !time.Now().Before(ctrl.pause.end) {
			ctrl.pause = nil
		}

		if err := ctrl.reconcile(ctx, r, logger); err != nil {
			return err
		}

		if ctrl.pause != nil {
			next.Reset(time.Until(ctrl.pause.end))
		}

		r.ResetRestartBackoff()
	}
}

func (ctrl *BackupController) reconcile(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	spec, err := readBackupSpec(ctx, r)
	if err != nil {
		return err
	}

	if spec == nil {
		ctrl.stopJob()
		ctrl.pause = nil

		return ctrl.releaseVolume(ctx, r)
	}

	varLib, err := ctrl.acquireVolume(ctx, r)
	if err != nil {
		return err
	}

	if varLib == "" {
		return nil
	}

	if ctrl.job != nil && !reflect.DeepEqual(ctrl.job.spec, spec) {
		ctrl.stopJob()
	}

	if ctrl.job == nil && !ctrl.pause.covers(spec) {
		ctrl.startJob(ctx, logger, spec, varLib)
	}

	return nil
}

// acquireVolume returns the path of /var/lib, or an empty string while it is not mounted.
func (ctrl *BackupController) acquireVolume(ctx context.Context, r controller.Runtime) (string, error) {
	request := block.NewVolumeMountRequest(block.NamespaceName, ctrl.mountID())

	if err := safe.WriterModify(ctx, r, request, func(request *block.VolumeMountRequest) error {
		request.TypedSpec().Requester = ctrl.Name()
		request.TypedSpec().VolumeID = backupVolumeID

		return nil
	}); err != nil {
		return "", fmt.Errorf("requesting the volume %q: %w", backupVolumeID, err)
	}

	status, err := safe.ReaderGetByID[*block.VolumeMountStatus](ctx, r, ctrl.mountID())
	if state.IsNotFoundError(err) {
		ctrl.stopJob()

		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("reading the mount status of %q: %w", backupVolumeID, err)
	}

	if status.Metadata().Phase() != resource.PhaseRunning {
		ctrl.stopJob()

		return "", ctrl.removeFinalizer(ctx, r, status)
	}

	if err = r.AddFinalizer(ctx, status.Metadata(), ctrl.Name()); err != nil {
		return "", fmt.Errorf("holding the volume %q: %w", backupVolumeID, err)
	}

	return status.TypedSpec().Target, nil
}

func (ctrl *BackupController) releaseVolume(ctx context.Context, r controller.Runtime) error {
	status, err := safe.ReaderGetByID[*block.VolumeMountStatus](ctx, r, ctrl.mountID())
	if err != nil && !state.IsNotFoundError(err) {
		return fmt.Errorf("reading the mount status of %q: %w", backupVolumeID, err)
	}

	if status != nil {
		if err := ctrl.removeFinalizer(ctx, r, status); err != nil {
			return err
		}
	}

	request := block.NewVolumeMountRequest(block.NamespaceName, ctrl.mountID()).Metadata()

	ready, err := r.Teardown(ctx, request)
	if state.IsNotFoundError(err) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("releasing the volume %q: %w", backupVolumeID, err)
	}

	if !ready {
		return nil
	}

	if err = r.Destroy(ctx, request); err != nil {
		return fmt.Errorf("removing the mount request of %q: %w", backupVolumeID, err)
	}

	return nil
}

func (ctrl *BackupController) removeFinalizer(ctx context.Context, r controller.Runtime, status *block.VolumeMountStatus) error {
	if !status.Metadata().Finalizers().Has(ctrl.Name()) {
		return nil
	}

	if err := r.RemoveFinalizer(ctx, status.Metadata(), ctrl.Name()); err != nil {
		return fmt.Errorf("letting go of the volume %q: %w", backupVolumeID, err)
	}

	return nil
}

// backupJob is a backup that runs in the background, so that the controller can stop it at any time.
type backupJob struct {
	spec   *BackupSpec
	cancel context.CancelFunc
	done   chan backupResult
}

type backupResult struct {
	// next is the time until the next backup.
	next time.Duration
	err  error
}

// backupPause is the time between two backups, or between a failed backup and the next attempt.
type backupPause struct {
	spec *BackupSpec
	end  time.Time
}

// covers reports whether a backup with these settings has to wait. Events do not end the pause: otherwise
// every change of the machine configuration or of the volume would upload a full snapshot after a failure.
// Only other settings for the backup do, because they may be the fix.
func (p *backupPause) covers(spec *BackupSpec) bool {
	return p != nil && reflect.DeepEqual(p.spec, spec)
}

func (ctrl *BackupController) startJob(ctx context.Context, logger *zap.Logger, spec *BackupSpec, varLib string) {
	ctx, cancel := context.WithCancel(ctx)

	job := &backupJob{spec: spec, cancel: cancel, done: make(chan backupResult, 1)}

	go func() {
		defer cancel()

		next, err := ctrl.Backup(ctx, logger, spec, varLib)
		job.done <- backupResult{next: next, err: err}
	}()

	ctrl.job = job
	ctrl.pause = nil
}

// nextStart returns the time until the backup after the current job starts.
func (ctrl *BackupController) nextStart(logger *zap.Logger, result backupResult) time.Duration {
	if result.err == nil {
		ctrl.retry.Reset()

		return result.next
	}

	if errors.Is(result.err, concurrency.ErrLocked) {
		// Look again soon in case the other node fails. The pauses after failures stay as long as they
		// are: otherwise the nodes would upload a large snapshot in turn, without a pause.
		return backupLockRetry
	}

	ctrl.retry.MaxInterval = min(backupLastRetry, ctrl.job.spec.Interval)
	delay := ctrl.retry.NextBackOff()

	logger.Warn("etcd backup failed", zap.Duration("retry_in", delay), zap.Error(result.err))

	return delay
}

func (ctrl *BackupController) jobDone() <-chan backupResult {
	if ctrl.job == nil {
		return nil
	}

	return ctrl.job.done
}

func (ctrl *BackupController) stopJob() {
	if ctrl.job == nil {
		return
	}

	ctrl.job.cancel()
	<-ctrl.job.done

	ctrl.job = nil
}
