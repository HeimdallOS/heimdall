// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/dustin/go-humanize"
	"go.uber.org/zap"
	"golang.org/x/sys/unix"

	"github.com/siderolabs/talos/internal/pkg/etcdbackup"
	"github.com/siderolabs/talos/internal/pkg/selinux"
	"github.com/siderolabs/talos/internal/pkg/selinux/selabel"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// backupReservedSpace is the space in bytes that a snapshot leaves free. etcd stops when it cannot write
// its log to the same file system.
const backupReservedSpace = 1 << 30

// backupEtcd is what a backup needs from etcd.
type backupEtcd interface {
	snapshotSource
	ReadRecord(ctx context.Context) (backupRecord, error)
	WriteRecord(ctx context.Context, record backupRecord) error
}

type snapshotSource interface {
	DatabaseSize(ctx context.Context) (int64, error)
	Snapshot(ctx context.Context) (io.ReadCloser, error)
}

// backup takes the backup of the current time slot, unless a control plane node has taken it already.
// The error is concurrency.ErrLocked if another node is taking it now.
func (ctrl *BackupController) backup(ctx context.Context, logger *zap.Logger, spec *BackupSpec, varLib string) (BackupOutcome, error) {
	ctx, cancel := context.WithTimeout(ctx, constants.EtcdBackupTimeout)
	defer cancel()

	run := &backupRun{logger: logger, spec: spec, varLib: varLib, upload: ctrl.upload}

	return withBackupLock(ctx, run.takeIfDue)
}

type backupRun struct {
	logger *zap.Logger
	spec   *BackupSpec
	varLib string
	upload func(ctx context.Context, spec *BackupSpec, key, snapshot string) error
}

func (run *backupRun) takeIfDue(ctx context.Context, etcd backupEtcd) (BackupOutcome, error) {
	slot := time.Now().Truncate(run.spec.Interval)

	record, err := etcd.ReadRecord(ctx)
	if err != nil {
		return BackupOutcome{}, err //nolint:wrapcheck // the error says what failed
	}

	var outcome BackupOutcome

	if record.due(slot, time.Now()) {
		outcome.Warning, err = run.take(ctx, etcd, &record, slot)
	}

	outcome.Next = max(time.Second, time.Until(slot.Add(run.spec.Interval)))
	outcome.LastBackup, outcome.Location = record.LastBackup, record.Location

	return outcome, err
}

// take updates the record once the snapshot is in the bucket. The warning says why old ones are still there.
func (run *backupRun) take(ctx context.Context, etcd backupEtcd, record *backupRecord, slot time.Time) (warning, err error) {
	// The series goes to etcd before the snapshot, so that the series does not change if this attempt fails.
	if err := etcd.WriteRecord(ctx, *record); err != nil {
		return nil, err //nolint:wrapcheck // the error says what failed
	}

	snapshot, err := stageSnapshot(ctx, etcd, run.varLib, run.spec.Recipients)
	if err != nil {
		return nil, err
	}

	defer func() {
		if err := os.Remove(snapshot); err != nil {
			run.logger.Warn("error removing the staged etcd snapshot", zap.Error(err))
		}
	}()

	key := etcdbackup.NewSnapshotKey(run.spec.ClusterID, record.Series, slot)

	warning = run.upload(ctx, run.spec, key, snapshot)
	if warning != nil && !errors.Is(warning, errNotPruned) {
		return nil, warning
	}

	// The snapshot is in the bucket. Without this record the node would upload the next one in a minute.
	record.LastSlot, record.LastBackup, record.Location = slot, time.Now().UTC(), etcdbackup.URL(run.spec.Bucket, key)

	if err := etcd.WriteRecord(ctx, *record); err != nil {
		return warning, err //nolint:wrapcheck // the error says what failed
	}

	run.logger.Info("etcd backup saved", zap.String("location", record.Location))

	if warning != nil {
		run.logger.Warn("the bucket has more etcd backups than configured", zap.Int("keep", run.spec.Keep), zap.Error(warning))
	}

	return warning, nil
}

// stageSnapshot writes an encrypted snapshot under /var/lib and returns its path.
//
// etcd holds a read transaction open while it sends a snapshot, and its database file grows in the
// meantime. So the snapshot goes to the disk first and does not wait for the network.
func stageSnapshot(ctx context.Context, etcd snapshotSource, varLib string, recipients []string) (path string, err error) {
	dir, err := emptyStagingDirectory(varLib)
	if err != nil {
		return "", err
	}

	if err := checkFreeSpace(ctx, etcd, dir); err != nil {
		return "", err
	}

	file, err := os.CreateTemp(dir, "*.db.age")
	if err != nil {
		return "", fmt.Errorf("creating the file for the snapshot: %w", err)
	}

	defer func() {
		if err = errors.Join(err, file.Close()); err != nil {
			err = errors.Join(err, os.Remove(file.Name()))
		}
	}()

	snapshot, err := etcd.Snapshot(ctx)
	if err != nil {
		return "", fmt.Errorf("starting the etcd snapshot: %w", err)
	}

	defer snapshot.Close() //nolint:errcheck

	if err := etcdbackup.Encrypt(file, snapshot, recipients); err != nil {
		return "", err //nolint:wrapcheck // the error says what failed
	}

	return file.Name(), nil
}

func emptyStagingDirectory(varLib string) (string, error) {
	dir := filepath.Join(varLib, constants.EtcdBackupStagingDirectory)

	// A node that lost power during an upload has left its snapshot there.
	if err := os.RemoveAll(dir); err != nil {
		return "", fmt.Errorf("removing earlier snapshots: %w", err)
	}

	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating the directory for the snapshot: %w", err)
	}

	if err := selinux.SetLabel(dir, selabel.EtcdBackupData()); err != nil {
		return "", fmt.Errorf("labeling %q: %w", dir, err)
	}

	return dir, nil
}

func checkFreeSpace(ctx context.Context, etcd snapshotSource, dir string) error {
	size, err := etcd.DatabaseSize(ctx)
	if err != nil {
		return err //nolint:wrapcheck // the error says what failed
	}

	var stat unix.Statfs_t
	if err = unix.Statfs(dir, &stat); err != nil {
		return fmt.Errorf("reading the free space of %q: %w", dir, err)
	}

	free, need := stat.Bavail*uint64(stat.Bsize), uint64(size)+backupReservedSpace
	if free < need {
		return fmt.Errorf("%q has %s free, but the etcd snapshot needs %s: free some space or defragment etcd",
			dir, humanize.IBytes(free), humanize.IBytes(need))
	}

	return nil
}
