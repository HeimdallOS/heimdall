// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"

	etcdcli "github.com/siderolabs/talos/internal/pkg/etcd"
	"github.com/siderolabs/talos/internal/pkg/etcdbackup"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

const (
	// backupRequestTimeout limits every request to etcd except the snapshot. An etcd that does not
	// answer must show up in the log soon.
	backupRequestTimeout = 30 * time.Second
	// backupLockTTL is how long the lock of a node outlives the node.
	backupLockTTL = time.Minute
	// backupClockSkew is how far a node's clock may be ahead of this one before its record is ignored.
	backupClockSkew = 5 * time.Minute
)

// backupRecord is what the control plane nodes share about the backups. It is stored in etcd, so it is
// a part of every snapshot.
type backupRecord struct {
	EtcdClusterID string    `json:"etcdClusterID"`
	Series        string    `json:"series"`
	LastSlot      time.Time `json:"lastSlot"`
	// LastBackup and Location tell all nodes about the last backup, whichever of them has taken it.
	LastBackup time.Time `json:"lastBackup"`
	Location   string    `json:"location"`
}

// forCluster returns the record if it belongs to this etcd cluster, or the start of a new series.
//
// Retention works within a series. A new empty etcd cluster has no record, so it never deletes the
// snapshots of the cluster it replaces. A restored cluster has the record of the original, but another
// cluster ID (see RestoreSnapshot), so it does not touch the snapshots of the original either.
func (r backupRecord) forCluster(etcdClusterID string, now time.Time) backupRecord {
	if r.Series != "" && r.EtcdClusterID == etcdClusterID {
		return r
	}

	return backupRecord{EtcdClusterID: etcdClusterID, Series: etcdbackup.TimeID(now)}
}

// due reports whether the backup of the current time slot is still to be taken.
//
// A record from the future comes from a node whose clock is wrong. Trusting it would stop all backups
// until that time.
func (r backupRecord) due(slot, now time.Time) bool {
	return r.LastSlot.Before(slot) || r.LastSlot.After(now.Add(backupClockSkew))
}

// lockedEtcd is the etcd of this node while the node holds the backup lock.
type lockedEtcd struct {
	*etcdcli.Client

	mutex *concurrency.Mutex
}

// withBackupLock runs a function while this node holds the backup lock. The context of the function ends
// when the node loses the lock. The error is concurrency.ErrLocked if another node has the lock.
func withBackupLock(ctx context.Context, locked func(context.Context, backupEtcd) (BackupOutcome, error)) (outcome BackupOutcome, err error) {
	client, err := etcdcli.NewLocalClient(ctx)
	if err != nil {
		return BackupOutcome{}, fmt.Errorf("connecting to the etcd of this node: %w", err)
	}

	defer func() { err = errors.Join(err, client.Close()) }()

	session, err := newBackupSession(ctx, client)
	if err != nil {
		return BackupOutcome{}, err
	}

	defer func() { err = errors.Join(err, client.RevokeSession(ctx, session)) }()

	mutex := concurrency.NewMutex(session, constants.EtcdBackupMutex)

	lockCtx, cancelLock := context.WithTimeout(ctx, backupRequestTimeout)
	defer cancelLock()

	if err = mutex.TryLock(lockCtx); err != nil {
		return BackupOutcome{}, fmt.Errorf("taking the backup lock: %w", err)
	}

	ctx, cancel := context.WithCancel(session.Ctx())
	defer cancel()

	return locked(ctx, &lockedEtcd{Client: client, mutex: mutex})
}

func newBackupSession(ctx context.Context, client *etcdcli.Client) (*concurrency.Session, error) {
	grantCtx, cancel := context.WithTimeout(ctx, backupRequestTimeout)
	defer cancel()

	// NewSession would wait for its lease as long as the backup may take
	lease, err := client.Grant(grantCtx, int64(backupLockTTL.Seconds()))
	if err != nil {
		return nil, fmt.Errorf("creating a lease for the backup lock: %w", err)
	}

	session, err := concurrency.NewSession(client.Client, concurrency.WithContext(ctx), concurrency.WithLease(lease.ID))
	if err != nil {
		return nil, fmt.Errorf("keeping the lease for the backup lock: %w", err)
	}

	return session, nil
}

// DatabaseSize returns the size of a snapshot in bytes.
func (e *lockedEtcd) DatabaseSize(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, backupRequestTimeout)
	defer cancel()

	status, err := e.Status(ctx, e.Endpoints()[0])
	if err != nil {
		return 0, fmt.Errorf("reading the size of the etcd database: %w", err)
	}

	return status.DbSize, nil
}

// ReadRecord returns the shared record of this etcd cluster.
func (e *lockedEtcd) ReadRecord(ctx context.Context) (backupRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, backupRequestTimeout)
	defer cancel()

	response, err := e.Get(ctx, constants.EtcdBackupRecordKey)
	if err != nil {
		return backupRecord{}, fmt.Errorf("reading the time of the last backup: %w", err)
	}

	var record backupRecord

	if len(response.Kvs) > 0 {
		if err = json.Unmarshal(response.Kvs[0].Value, &record); err != nil {
			return backupRecord{}, fmt.Errorf("reading the record of the last backup in etcd key %q: %w", constants.EtcdBackupRecordKey, err)
		}
	}

	return record.forCluster(strconv.FormatUint(response.Header.ClusterId, 16), time.Now()), nil
}

// WriteRecord fails if the node has lost the backup lock.
func (e *lockedEtcd) WriteRecord(ctx context.Context, record backupRecord) error {
	ctx, cancel := context.WithTimeout(ctx, backupRequestTimeout)
	defer cancel()

	value, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encoding the backup record: %w", err)
	}

	response, err := e.Txn(ctx).If(e.mutex.IsOwner()).Then(clientv3.OpPut(constants.EtcdBackupRecordKey, string(value))).Commit()
	if err != nil {
		return fmt.Errorf("writing the backup record: %w", err)
	}

	if !response.Succeeded {
		return errors.New("writing the backup record: this node has lost the backup lock")
	}

	return nil
}
