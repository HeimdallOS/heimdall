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

	etcdcli "github.com/siderolabs/talos/internal/pkg/etcd"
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
// It returns the time until the next slot, or concurrency.ErrLocked if another node is taking it now.
func (ctrl *BackupController) backup(ctx context.Context, logger *zap.Logger, spec *BackupSpec, varLib string) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, constants.EtcdBackupTimeout)
	defer cancel()

	run := &backupRun{logger: logger, spec: spec, varLib: varLib, upload: ctrl.upload}

	client, err := etcdcli.NewLocalClient(ctx)
	if err != nil {
		return 0, fmt.Errorf("connecting to the etcd of this node: %w", err)
	}

	defer client.Close() //nolint:errcheck

	return withBackupLock(ctx, client, run.takeIfDue)
}

type backupRun struct {
	logger *zap.Logger
	spec   *BackupSpec
	varLib string
	upload func(ctx context.Context, spec *BackupSpec, object etcdbackup.Object, snapshot string) error
}

func (run *backupRun) takeIfDue(ctx context.Context, etcd backupEtcd) (time.Duration, error) {
	slot := time.Now().Truncate(run.spec.Interval)

	record, err := etcd.ReadRecord(ctx)
	if err != nil {
		return 0, err //nolint:wrapcheck // the error says what failed
	}

	if record.due(slot, time.Now()) {
		if err := run.take(ctx, etcd, record, slot); err != nil {
			return 0, err
		}
	}

	return max(time.Second, time.Until(slot.Add(run.spec.Interval))), nil
}

func (run *backupRun) take(ctx context.Context, etcd backupEtcd, record backupRecord, slot time.Time) error {
	// The series goes to etcd before the snapshot, so that the series does not change if this attempt fails.
	if err := etcd.WriteRecord(ctx, record); err != nil {
		return err //nolint:wrapcheck // the error says what failed
	}

	key := etcdbackup.NewSnapshotKey(run.spec.ClusterID, record.Series, slot)
	authenticator := etcdbackup.NewAuthenticator(run.spec.Secrets.HMACKey, key)

	snapshot, err := stageSnapshot(ctx, etcd, run.varLib, run.spec.Recipients, authenticator)
	if err != nil {
		return err
	}

	defer func() {
		if err := os.Remove(snapshot); err != nil {
			run.logger.Warn("error removing the staged etcd snapshot", zap.Error(err))
		}
	}()

	err = run.upload(ctx, run.spec, etcdbackup.Object{Key: key, HMAC: authenticator.HMAC()}, snapshot)
	if err != nil && !errors.Is(err, errNotPruned) {
		return err
	}

	// The snapshot is in the bucket. Without this record the node would upload the next one in a minute.
	record.LastSlot = slot

	if err := etcd.WriteRecord(ctx, record); err != nil {
		return err //nolint:wrapcheck // the error says what failed
	}

	run.logger.Info("etcd backup saved", zap.String("bucket", run.spec.Bucket), zap.String("key", key))

	if err != nil {
		run.logger.Warn("the bucket has more etcd backups than configured", zap.Int("keep", run.spec.Keep), zap.Error(err))
	}

	return nil
}

// stageSnapshot writes an encrypted snapshot under /var/lib and to the authenticator, and returns its path.
//
// etcd holds a read transaction open while it sends a snapshot, and its database file grows in the
// meantime. So the snapshot goes to the disk first and does not wait for the network.
func stageSnapshot(ctx context.Context, etcd snapshotSource, varLib string, recipients []string, authenticator io.Writer) (path string, err error) {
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

	if err := etcdbackup.Encrypt(io.MultiWriter(file, authenticator), snapshot, recipients); err != nil {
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
