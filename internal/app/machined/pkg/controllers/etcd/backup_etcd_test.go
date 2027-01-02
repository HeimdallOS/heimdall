// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"context"
	"io"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"
	"go.etcd.io/etcd/server/v3/embed"
	"go.uber.org/zap"

	etcdcli "github.com/siderolabs/talos/internal/pkg/etcd"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// startEtcd starts an etcd in this process and returns a function that connects to it.
func startEtcd(t *testing.T) (connect func() *etcdcli.Client) {
	t.Helper()

	dir := t.TempDir()
	socket := func(name string) []url.URL { return []url.URL{{Scheme: "unix", Path: filepath.Join(dir, name)}} }

	cfg := embed.NewConfig()
	cfg.Dir = filepath.Join(dir, "data")
	cfg.ListenClientUrls, cfg.AdvertiseClientUrls = socket("client"), socket("client")
	cfg.ListenPeerUrls, cfg.AdvertisePeerUrls = socket("peer"), socket("peer")
	cfg.InitialCluster = cfg.InitialClusterFromName(cfg.Name)
	cfg.ZapLoggerBuilder = embed.NewZapLoggerBuilder(zap.NewNop())

	server, err := embed.StartEtcd(cfg)
	require.NoError(t, err)
	t.Cleanup(server.Close)

	select {
	case <-server.Server.ReadyNotify():
	case <-time.After(time.Minute):
		require.FailNow(t, "etcd did not start")
	}

	return func() *etcdcli.Client {
		client, err := clientv3.New(clientv3.Config{Endpoints: []string{cfg.ListenClientUrls[0].String()}, Logger: zap.NewNop()})
		require.NoError(t, err)
		t.Cleanup(func() { client.Close() }) //nolint:errcheck

		return &etcdcli.Client{Client: client}
	}
}

func TestBackupLock(t *testing.T) {
	t.Parallel()

	connect := startEtcd(t)
	node, other := connect(), connect()

	delay, err := withBackupLock(t.Context(), node, func(ctx context.Context, _ backupEtcd) (time.Duration, error) {
		_, err := withBackupLock(ctx, other, func(context.Context, backupEtcd) (time.Duration, error) {
			t.Error("two nodes took a backup at the same time")

			return 0, nil
		})
		require.ErrorIs(t, err, concurrency.ErrLocked)

		return time.Hour, nil
	})
	require.NoError(t, err)
	require.Equal(t, time.Hour, delay)

	// the next node does not have to wait until the lock expires
	_, err = withBackupLock(t.Context(), other, func(context.Context, backupEtcd) (time.Duration, error) { return 0, nil })
	require.NoError(t, err)

	leases, err := node.Leases(t.Context())
	require.NoError(t, err)
	require.Empty(t, leases.Leases)
}

func TestBackupRecordInEtcd(t *testing.T) {
	t.Parallel()

	connect := startEtcd(t)
	node, other := connect(), connect()
	slot := time.Date(2026, 1, 3, 13, 0, 0, 0, time.UTC)

	var saved backupRecord

	_, err := withBackupLock(t.Context(), node, func(ctx context.Context, etcd backupEtcd) (time.Duration, error) {
		var err error

		saved, err = etcd.ReadRecord(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, saved.Series, "an etcd without a record starts a series")
		require.NotEmpty(t, saved.EtcdClusterID)

		saved.LastSlot = slot

		return 0, etcd.WriteRecord(ctx, saved)
	})
	require.NoError(t, err)

	_, err = withBackupLock(t.Context(), other, func(ctx context.Context, etcd backupEtcd) (time.Duration, error) {
		record, err := etcd.ReadRecord(ctx)
		require.NoError(t, err)
		require.Equal(t, saved, record, "all nodes continue the same series")

		return 0, nil
	})
	require.NoError(t, err)

	_, err = node.Put(t.Context(), constants.EtcdBackupRecordKey, "{")
	require.NoError(t, err)

	_, err = withBackupLock(t.Context(), node, func(ctx context.Context, etcd backupEtcd) (time.Duration, error) {
		_, err := etcd.ReadRecord(ctx)

		return 0, err
	})
	require.ErrorContains(t, err, constants.EtcdBackupRecordKey, "the error names the key that somebody has to repair")
}

func TestLostBackupLock(t *testing.T) {
	t.Parallel()

	connect := startEtcd(t)
	node, other := connect(), connect()

	_, err := withBackupLock(t.Context(), node, func(ctx context.Context, etcd backupEtcd) (time.Duration, error) {
		leases, err := other.Leases(t.Context())
		require.NoError(t, err)
		require.Len(t, leases.Leases, 1)

		// as if the node had not reached etcd for longer than the lock lives
		_, err = other.Revoke(t.Context(), leases.Leases[0].ID)
		require.NoError(t, err)

		require.ErrorContains(t, etcd.WriteRecord(t.Context(), backupRecord{Series: "late"}), "lost the backup lock")

		select {
		case <-ctx.Done():
		case <-time.After(backupLockTTL):
			t.Error("the backup went on without the lock")
		}

		return 0, context.Cause(ctx)
	})
	require.Error(t, err)

	response, err := other.Get(t.Context(), constants.EtcdBackupRecordKey)
	require.NoError(t, err)
	require.Empty(t, response.Kvs)
}

func TestSnapshotOfEtcd(t *testing.T) {
	t.Parallel()

	connect := startEtcd(t)

	_, err := withBackupLock(t.Context(), connect(), func(ctx context.Context, etcd backupEtcd) (time.Duration, error) {
		size, err := etcd.DatabaseSize(ctx)
		require.NoError(t, err)

		snapshot, err := etcd.Snapshot(ctx)
		require.NoError(t, err)

		written, err := io.Copy(io.Discard, snapshot)
		require.NoError(t, err)
		require.GreaterOrEqual(t, written, size, "the check of the free space relies on this size")

		return 0, snapshot.Close()
	})
	require.NoError(t, err)
}
