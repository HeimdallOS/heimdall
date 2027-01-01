// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/cenkalti/backoff/v7"
	"github.com/siderolabs/go-cmd/pkg/cmd/proc/reaper"
	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/client/v3/concurrency"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest"

	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner"
	"github.com/siderolabs/talos/internal/pkg/capability"
	"github.com/siderolabs/talos/internal/pkg/etcdbackup"
	"github.com/siderolabs/talos/internal/pkg/selinux/selabel"
	configconfig "github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

func TestBackupSeries(t *testing.T) {
	now := time.Date(2026, 1, 3, 10, 20, 0, 0, time.UTC)

	first := backupRecord{}.forCluster("a", now)
	require.Equal(t, "a", first.EtcdClusterID)
	require.Regexp(t, `^20260103T102000Z-[a-z2-7]{8}$`, first.Series)
	require.True(t, first.due(now.Truncate(time.Hour), now), "a new cluster takes its first backup at once")

	first.LastSlot = now
	require.Equal(t, first, first.forCluster("a", now.Add(time.Hour)), "the same cluster continues its series")

	restored := first.forCluster("b", now)
	require.NotEqual(t, first.Series, restored.Series, "a copy must not delete the snapshots of the original")
	require.Zero(t, restored.LastSlot)
	require.NotEqual(t, first.Series, backupRecord{}.forCluster("a", now).Series, "nor must an empty cluster on the same addresses")
}

func TestBackupDue(t *testing.T) {
	now := time.Date(2026, 1, 3, 13, 20, 0, 0, time.UTC)
	at := func(hour, minute int) time.Time { return time.Date(2026, 1, 3, hour, minute, 0, 0, time.UTC) }

	for _, tc := range []struct {
		name     string
		interval time.Duration
		last     time.Time
		expected bool
	}{
		{"the last slot is over", time.Hour, at(12, 0), true},
		{"this slot is done", time.Hour, at(13, 0), false},
		{"the interval went from 1h to 6h", 6 * time.Hour, at(13, 0), false},
		{"the interval went from 6h to 1h", time.Hour, at(12, 0), true},
		{"another node's clock is a little ahead", time.Minute, at(13, 24), false},
		{"another node's clock was a day ahead", time.Hour, now.Add(24 * time.Hour), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, backupRecord{LastSlot: tc.last}.due(now.Truncate(tc.interval), now))
		})
	}
}

// fakeEtcd records what a backup does in log.
type fakeEtcd struct {
	log      *[]string
	record   backupRecord
	size     int64
	snapshot io.Reader
}

func (f *fakeEtcd) DatabaseSize(context.Context) (int64, error) {
	return f.size, nil
}

func (f *fakeEtcd) Snapshot(context.Context) (io.ReadCloser, error) {
	*f.log = append(*f.log, "snapshot")

	return io.NopCloser(f.snapshot), nil
}

func (f *fakeEtcd) ReadRecord(context.Context) (backupRecord, error) {
	return f.record, nil
}

func (f *fakeEtcd) WriteRecord(ctx context.Context, record backupRecord) error {
	f.record = record
	*f.log = append(*f.log, "record")

	return ctx.Err()
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("etcd went away")
}

func testRecipient(t *testing.T) []string {
	t.Helper()

	identity, err := age.GenerateX25519Identity()
	require.NoError(t, err)

	return []string{identity.Recipient().String()}
}

func TestTakeIfDue(t *testing.T) {
	slot := time.Now().Truncate(24 * time.Hour)
	earlier := backupRecord{EtcdClusterID: "a", Series: "series", LastSlot: slot.Add(-24 * time.Hour)}
	done := backupRecord{EtcdClusterID: "a", Series: "series", LastSlot: slot}
	all := []string{"record", "snapshot", "upload", "record"}

	for _, tc := range []struct {
		name      string
		record    backupRecord
		size      int64
		uploadErr error
		log       []string
		after     backupRecord
		err       string
	}{
		{name: "a due backup", record: earlier, log: all, after: done},
		{name: "a backup that another node has taken", record: done, after: done},
		{name: "a saved backup without cleanup", record: earlier, uploadErr: errNotPruned, log: all, after: done},
		{name: "a failed upload", record: earlier, uploadErr: errors.New("no route to host"), log: all[:3], after: earlier, err: "no route to host"},
		{name: "a database that does not fit on the disk", record: earlier, size: 1 << 60, log: all[:1], after: earlier, err: "defragment etcd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log []string

			etcd := &fakeEtcd{log: &log, record: tc.record, size: tc.size, snapshot: strings.NewReader("private")}
			run := &backupRun{
				logger: zaptest.NewLogger(t), varLib: t.TempDir(),
				spec: &BackupSpec{
					Interval: 24 * time.Hour, ClusterID: "cluster", Recipients: testRecipient(t),
					Secrets: configconfig.EtcdBackupSecrets{HMACKey: "key"},
				},
				upload: func(_ context.Context, _ *BackupSpec, object etcdbackup.Object, snapshot string) error {
					log = append(log, "upload")

					require.Contains(t, object.Key, "/series/"+slot.UTC().Format("20060102T150405Z")+"-")

					data, err := os.ReadFile(snapshot)
					require.NoError(t, err)

					authenticator := etcdbackup.NewAuthenticator("key", object.Key)
					authenticator.Write(data)
					require.Equal(t, authenticator.HMAC(), object.HMAC, "the HMAC must cover the encrypted snapshot and its name")

					return tc.uploadErr
				},
			}

			next, err := run.takeIfDue(t.Context(), etcd)
			require.Equal(t, tc.log, log)
			require.Equal(t, tc.after, etcd.record)

			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			require.InDelta(t, time.Until(slot.Add(24*time.Hour)), next, float64(time.Minute))
		})
	}
}

func TestRetriesSlowDown(t *testing.T) {
	ctrl := &BackupController{retry: backoff.NewExponentialBackOff(), job: &backupJob{spec: &BackupSpec{Interval: 10 * time.Minute}}}
	ctrl.retry.InitialInterval = backupFirstRetry
	ctrl.retry.RandomizationFactor = 0
	failed := backupResult{err: errors.New("no route to host")}

	require.Equal(t, time.Minute, ctrl.nextStart(zap.NewNop(), failed))
	require.Greater(t, ctrl.nextStart(zap.NewNop(), failed), time.Minute)

	for range 10 {
		ctrl.nextStart(zap.NewNop(), failed)
	}

	require.Equal(t, 10*time.Minute, ctrl.nextStart(zap.NewNop(), failed), "an outage does not cost more than one interval")

	locked := backupResult{err: fmt.Errorf("taking the backup lock: %w", concurrency.ErrLocked)}
	require.Equal(t, time.Minute, ctrl.nextStart(zap.NewNop(), locked))
	require.Equal(t, 10*time.Minute, ctrl.nextStart(zap.NewNop(), failed), "an attempt of another node does not end the outage")

	require.Equal(t, time.Hour, ctrl.nextStart(zap.NewNop(), backupResult{next: time.Hour}))
	require.Equal(t, time.Minute, ctrl.nextStart(zap.NewNop(), failed), "a saved backup ends the outage")
}

func TestUploadError(t *testing.T) {
	ended := exec.CommandContext(t.Context(), "/bin/sh", "-c", "exit 3").Run()

	require.ErrorIs(t, uploadError(&runner.LastLogError{Err: ended}), errNotPruned)
	require.ErrorIs(t, uploadError(&runner.LastLogError{Err: &reaper.ExitError{ExitCode: 3}}), errNotPruned, "machined runs with a reaper")

	for _, err := range []error{&reaper.ExitError{ExitCode: 1}, errors.New("signal: killed")} {
		require.ErrorIs(t, uploadError(err), err)
		require.NotErrorIs(t, uploadError(err), errNotPruned)
	}
}

func TestUploadProcessHasNoRights(t *testing.T) {
	options := runner.DefaultOptions()
	spec := &BackupSpec{
		Secrets:     configconfig.EtcdBackupSecrets{AccessKeyID: "id", SecretAccessKey: "secret", HMACKey: "hmac key"},
		Environment: []string{"https_proxy=http://proxy"},
	}

	for _, set := range uploadOptions(spec, "/snapshot") {
		set(options)
	}

	args := strings.Join(uploadArgs(spec, etcdbackup.Object{Key: "key", HMAC: "0123"}), " ")
	require.Contains(t, args, "--hmac=0123")
	require.NotContains(t, args, "secret", "every user on the node can read the arguments")
	require.NotContains(t, args+strings.Join(options.Env, " "), "hmac key", "the process could make valid snapshots with it")

	require.True(t, options.OnlyOwnEnv, "in a container, the environment of machined has the whole machine configuration")
	require.Subset(t, options.Env, []string{"AWS_ACCESS_KEY_ID=id", "AWS_SECRET_ACCESS_KEY=secret", "https_proxy=http://proxy"})
	require.EqualValues(t, constants.EtcdBackupUserID, options.UID)
	require.EqualValues(t, constants.EtcdBackupUserID, options.GID)
	require.Len(t, options.DroppedCapabilities, len(capability.AllCapabilitiesSetLowercase()))
	require.Equal(t, selabel.EtcdBackup(), options.SelinuxLabel)
}

func TestStageSnapshot(t *testing.T) {
	var log []string

	varLib := t.TempDir()
	recipients := testRecipient(t)
	dir := filepath.Join(varLib, constants.EtcdBackupStagingDirectory)

	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "left.db.age"), []byte("after a power loss"), 0o600))

	path, err := stageSnapshot(t.Context(), &fakeEtcd{log: &log, snapshot: strings.NewReader("private")}, varLib, recipients, io.Discard)
	require.NoError(t, err)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, path, filepath.Join(dir, entries[0].Name()))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(data), "private")

	_, err = stageSnapshot(t.Context(), &fakeEtcd{log: &log, snapshot: failingReader{}}, varLib, recipients, io.Discard)
	require.ErrorContains(t, err, "etcd went away")

	entries, err = os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries, "a failed snapshot must not stay on the disk")
}
