// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package quorum

import (
	"context"
	"errors"
	"time"

	"go.uber.org/zap"
)

const (
	// noteTTL is how long a note stays in etcd when its node does not renew it. A node which loses
	// power leaves its note behind for this long.
	noteTTL = 30 * time.Second
	// renewInterval leaves room for two failed attempts before the note expires.
	renewInterval = noteTTL / 3
	// withdrawTimeout bounds the removal of the note while the node stops.
	withdrawTimeout = 10 * time.Second
)

// anyRevision posts a note without a look at the notes of the other nodes.
const anyRevision = 0

// leaseID is the etcd lease which a note hangs on.
type leaseID int64

// noteStore keeps the notes in etcd.
type noteStore interface {
	// Post writes the note unless another node has written one after the revision. The error is
	// errNotesChanged then.
	Post(ctx context.Context, note Note, revision int64) (leaseID, error)
	// Renew keeps the note for another noteTTL. The error is errNoteExpired when it is gone.
	Renew(ctx context.Context, lease leaseID) error
	// Withdraw removes the note of the member.
	Withdraw(ctx context.Context, memberID uint64) error
}

// postedNote is a note in etcd which is renewed in the background.
type postedNote struct {
	cluster cluster
	logger  *zap.Logger
	cancel  context.CancelFunc
	done    chan struct{}
	note    Note

	// holds is the number of requests which rely on the note. Guard.mu protects it.
	holds int
}

func startRenewing(ctx context.Context, etcdCluster cluster, note Note, lease leaseID, logger *zap.Logger) *postedNote {
	ctx, cancel := context.WithCancel(ctx)

	p := &postedNote{
		cluster: etcdCluster,
		logger:  logger.With(zap.String("action", note.Action)),
		cancel:  cancel,
		done:    make(chan struct{}),
		note:    note,
	}

	go p.keep(ctx, lease)

	return p
}

// keep renews the note until the context is canceled.
func (p *postedNote) keep(ctx context.Context, lease leaseID) {
	defer close(p.done)

	ticker := time.NewTicker(renewInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		err := p.cluster.Renew(ctx, lease)

		if errors.Is(err, errNoteExpired) {
			// The node is on its way down and cannot turn back, so the note is posted whatever the
			// other nodes do. They see it from now on.
			var newLease leaseID

			if newLease, err = p.cluster.Post(ctx, p.note, anyRevision); err == nil {
				lease = newLease
			}
		}

		if err != nil && ctx.Err() == nil {
			p.logger.Warn("cannot tell the other nodes that this node is about to stop", zap.Error(err))
		}
	}
}

// withdraw stops renewing the note and removes it from etcd.
func (p *postedNote) withdraw() {
	p.cancel()
	<-p.done

	ctx, cancel := context.WithTimeout(context.Background(), withdrawTimeout)
	defer cancel()

	for {
		err := p.cluster.Withdraw(ctx, p.note.MemberID)
		if err == nil {
			return
		}

		// the other members have to elect a new leader first if etcd on this node was the leader
		select {
		case <-time.After(retryInterval):
		case <-ctx.Done():
			// expected when etcd has lost its quorum with this node: the note then expires, or the
			// node removes it after the boot
			p.logger.Debug("the note of this node stays in etcd until it expires", zap.Error(err))

			return
		}
	}
}
