// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"go.etcd.io/etcd/client/v3/concurrency"

	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
)

// BackupOutcome is what a node knows after it looked at the backups.
type BackupOutcome struct {
	// Next is the time until the next backup is due.
	Next time.Duration
	// LastBackup and Location describe the last backup of the cluster. The time is zero if there is none
	// or if the node could not read about it.
	LastBackup time.Time
	Location   string
	// Warning says why the bucket still has old backups.
	Warning error
}

func updateBackupStatus(ctx context.Context, r controller.Writer, result backupResult, next time.Time) error {
	if err := safe.WriterModify(ctx, r, etcd.NewBackupStatus(), func(status *etcd.BackupStatus) error {
		*status.TypedSpec() = statusAfter(*status.TypedSpec(), result, next)

		return nil
	}); err != nil {
		return fmt.Errorf("updating the status of the etcd backups: %w", err)
	}

	return nil
}

func statusAfter(status etcd.BackupStatusSpec, result backupResult, next time.Time) etcd.BackupStatusSpec {
	status.NextAttempt = next

	if !result.outcome.LastBackup.IsZero() {
		status.LastBackup, status.Location = result.outcome.LastBackup, result.outcome.Location
	}

	if errors.Is(result.err, concurrency.ErrLocked) {
		return status // it is not known yet whether the other node has more luck
	}

	status.Error = ""

	if err := errors.Join(result.err, result.outcome.Warning); err != nil {
		status.Error = err.Error()
	}

	return status
}

func removeBackupStatus(ctx context.Context, r controller.Writer) error {
	if err := r.Destroy(ctx, etcd.NewBackupStatus().Metadata()); err != nil && !state.IsNotFoundError(err) {
		return fmt.Errorf("removing the status of the etcd backups: %w", err)
	}

	return nil
}
