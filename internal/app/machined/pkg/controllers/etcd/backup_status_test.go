// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/client/v3/concurrency"

	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
)

func TestStatusAfter(t *testing.T) {
	noon := time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC)
	next := noon.Add(time.Hour)
	failed := etcd.BackupStatusSpec{LastBackup: noon, Location: "s3://snapshots/noon", NextAttempt: noon, Error: "no route to host"}
	saved := BackupOutcome{LastBackup: next, Location: "s3://snapshots/next"}

	for _, tc := range []struct {
		name     string
		result   backupResult
		expected etcd.BackupStatusSpec
	}{
		{
			"a backup ends the outage",
			backupResult{outcome: saved},
			etcd.BackupStatusSpec{LastBackup: next, Location: "s3://snapshots/next", NextAttempt: next},
		},
		{
			"old backups are still there",
			backupResult{outcome: BackupOutcome{LastBackup: next, Location: "s3://snapshots/next", Warning: errNotPruned}},
			etcd.BackupStatusSpec{LastBackup: next, Location: "s3://snapshots/next", NextAttempt: next, Error: errNotPruned.Error()},
		},
		{
			"etcd does not answer",
			backupResult{err: errors.New("deadline exceeded")},
			etcd.BackupStatusSpec{LastBackup: noon, Location: "s3://snapshots/noon", NextAttempt: next, Error: "deadline exceeded"},
		},
		{
			"another node is taking the backup",
			backupResult{err: fmt.Errorf("taking the backup lock: %w", concurrency.ErrLocked)},
			etcd.BackupStatusSpec{LastBackup: noon, Location: "s3://snapshots/noon", NextAttempt: next, Error: "no route to host"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, statusAfter(failed, tc.result, next))
		})
	}
}
