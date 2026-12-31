// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package quorum

import (
	"context"
	"errors"
	"maps"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

var errNoAnswer = errors.New("etcd does not answer")

// fakeEtcd is an etcd cluster which the guards of several nodes share.
type fakeEtcd struct {
	mu       sync.Mutex
	down     map[uint64]string
	notes    map[uint64]fakeNote
	voters   []Member
	revision int64
	// failing makes every call fail, as when etcd has no leader.
	failing bool
	// readOnly makes every write fail, as when etcd has no space left.
	readOnly bool
	// quorum is the answer of HasQuorum.
	quorum bool
}

type fakeNote struct {
	expires  time.Time
	note     Note
	revision int64
	lease    leaseID
}

func newFakeEtcd(nodes int) *fakeEtcd {
	return &fakeEtcd{down: map[uint64]string{}, notes: map[uint64]fakeNote{}, voters: members(nodes), quorum: true, revision: 1}
}

// guard returns the guard of the node with the member ID.
func (f *fakeEtcd) guard(memberID uint64) *Guard {
	return &Guard{
		connect: func(context.Context) (cluster, error) { return &fakeCluster{etcd: f, self: memberID}, nil },
		logger:  zap.NewNop(),
	}
}

func (f *fakeEtcd) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()

	change()
}

// stopping returns the notes which have not expired.
func (f *fakeEtcd) stopping() map[uint64]Note {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.live()
}

func (f *fakeEtcd) live() map[uint64]Note {
	maps.DeleteFunc(f.notes, func(_ uint64, n fakeNote) bool { return time.Now().After(n.expires) })

	notes := map[uint64]Note{}

	for id, n := range f.notes {
		notes[id] = n.note
	}

	return notes
}

type fakeCluster struct {
	etcd *fakeEtcd
	self uint64
}

func (c *fakeCluster) Census(context.Context) (census, int64, error) {
	c.etcd.mu.Lock()

	if c.etcd.failing {
		c.etcd.mu.Unlock()

		return census{}, 0, errNoAnswer
	}

	count := census{self: c.self, voters: c.etcd.voters, notes: c.etcd.live(), down: maps.Clone(c.etcd.down)}
	revision := c.etcd.revision

	c.etcd.mu.Unlock()

	// asking the members takes a moment, in which another node can post its note
	time.Sleep(10 * time.Millisecond)

	return count, revision, nil
}

// HasQuorum takes as long as a member which does not answer.
func (c *fakeCluster) HasQuorum(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(callTimeout):
	}

	c.etcd.mu.Lock()
	defer c.etcd.mu.Unlock()

	return c.etcd.quorum
}

func (c *fakeCluster) Self(ctx context.Context) (uint64, error) {
	c.etcd.mu.Lock()
	failing := c.etcd.failing
	c.etcd.mu.Unlock()

	if failing {
		<-ctx.Done()

		return 0, ctx.Err()
	}

	return c.self, nil
}

func (c *fakeCluster) Post(_ context.Context, note Note, revision int64) (leaseID, error) {
	c.etcd.mu.Lock()
	defer c.etcd.mu.Unlock()

	if c.etcd.failing {
		return 0, errNoAnswer
	}

	if c.etcd.readOnly {
		return 0, errReadOnly
	}

	if revision != anyRevision {
		for id := range c.etcd.live() {
			if c.etcd.notes[id].revision > revision {
				return 0, errNotesChanged
			}
		}
	}

	c.etcd.revision++
	c.etcd.notes[note.MemberID] = fakeNote{
		note: note, revision: c.etcd.revision, lease: leaseID(c.etcd.revision), expires: time.Now().Add(noteTTL),
	}

	return leaseID(c.etcd.revision), nil
}

func (c *fakeCluster) Renew(_ context.Context, lease leaseID) error {
	c.etcd.mu.Lock()
	defer c.etcd.mu.Unlock()

	if c.etcd.failing {
		return errNoAnswer
	}

	c.etcd.live()

	n, ok := c.etcd.notes[c.self]
	if !ok || n.lease != lease {
		return errNoteExpired
	}

	n.expires = time.Now().Add(noteTTL)
	c.etcd.notes[c.self] = n

	return nil
}

func (c *fakeCluster) Withdraw(ctx context.Context, memberID uint64) error {
	c.etcd.mu.Lock()
	defer c.etcd.mu.Unlock()

	if c.etcd.failing {
		return errNoAnswer
	}

	delete(c.etcd.notes, memberID)

	return ctx.Err()
}

func (c *fakeCluster) Close() error { return nil }

func requireRefused(t *testing.T, err error, reason string) {
	t.Helper()

	var refused *RefusedError

	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Reason, reason)
}

func TestOneOfThreeNodesStopsWhenAllAreAskedAtOnce(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)

		var (
			wg      sync.WaitGroup
			mu      sync.Mutex
			allowed []*Hold
			refused int
		)

		for id := uint64(1); id <= 3; id++ {
			wg.Go(func() {
				hold, err := etcd.guard(id).Enter(t.Context(), Reboot)

				mu.Lock()
				defer mu.Unlock()

				if err != nil {
					requireRefused(t, err, "is about to reboot")

					refused++

					return
				}

				allowed = append(allowed, hold)
			})
		}

		wg.Wait()

		require.Len(t, allowed, 1)
		assert.Equal(t, 2, refused)
		assert.Len(t, etcd.stopping(), 1)

		allowed[0].Release()

		assert.Empty(t, etcd.stopping())
	})
}

func TestNoteStaysUntilEtcdHasStopped(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)

		hold, err := etcd.guard(1).Enter(t.Context(), Upgrade)
		require.NoError(t, err)

		// draining the node takes much longer than the note lives without being renewed
		time.Sleep(10 * noteTTL)

		_, err = etcd.guard(2).Enter(t.Context(), Reboot)
		requireRefused(t, err, "cp-1 is about to upgrade")

		etcd.set(func() { etcd.down[1] = "no answer in 5s" })
		EtcdStopped(hold.Context(t.Context()))
		synctest.Wait()

		assert.Empty(t, etcd.stopping())

		_, err = etcd.guard(2).Enter(t.Context(), Reboot)
		requireRefused(t, err, "cp-1 is down")

		hold.Release()
	})
}

func TestNoteIsRemovedWhenTheOldLeaderStops(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)

		hold, err := etcd.guard(1).Enter(t.Context(), Reboot)
		require.NoError(t, err)

		// the other members elect a new leader
		etcd.set(func() { etcd.failing = true })
		time.AfterFunc(withdrawTimeout/2, func() {
			etcd.set(func() { etcd.failing = false })
		})

		EtcdStopped(hold.Context(t.Context()))
		time.Sleep(withdrawTimeout)

		assert.Empty(t, etcd.stopping())

		hold.Release()
	})
}

func TestExpiredNoteIsPostedAgain(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)

		hold, err := etcd.guard(1).Enter(t.Context(), Reboot)
		require.NoError(t, err)

		etcd.set(func() { etcd.failing = true })
		// not a multiple of renewInterval, so that nothing else happens at the same instant
		time.Sleep(2*noteTTL + time.Second)
		etcd.set(func() { etcd.failing = false })

		assert.Empty(t, etcd.stopping())

		time.Sleep(renewInterval)

		assert.Contains(t, etcd.stopping(), uint64(1))

		hold.Release()

		assert.Empty(t, etcd.stopping())
	})
}

func TestNoteOfTwoRequestsStaysUntilBothEnd(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)
		guard := etcd.guard(1)

		reboot, err := guard.Enter(t.Context(), Reboot)
		require.NoError(t, err)

		// the second request finds a reboot in progress and gives up
		again, err := guard.Enter(t.Context(), Reboot)
		require.NoError(t, err)

		again.Release()
		again.Release()

		assert.Len(t, etcd.stopping(), 1)

		reboot.Release()

		assert.Empty(t, etcd.stopping())
	})
}

func TestNodeStopsWhenEtcdHasNoQuorumAlready(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)
		etcd.failing, etcd.quorum = true, false

		hold, err := etcd.guard(1).Enter(t.Context(), Shutdown)
		require.NoError(t, err)

		hold.Release()
	})
}

func TestNodeStaysUpWhenEtcdDoesNotAnswerButHasQuorum(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)
		etcd.failing = true

		_, err := etcd.guard(1).Enter(t.Context(), Reboot)
		requireRefused(t, err, errNoAnswer.Error())
	})
}

func TestElectionOfALeaderIsNotALostQuorum(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)
		etcd.failing, etcd.quorum = true, false
		etcd.down[2] = "no answer in 5s"

		time.AfterFunc(patience/2, func() {
			etcd.set(func() { etcd.failing, etcd.quorum = false, true })
		})

		_, err := etcd.guard(1).Enter(t.Context(), Reboot)
		requireRefused(t, err, "cp-2 is down")
	})
}

func TestNodeWithoutEtcdStops(t *testing.T) {
	t.Parallel()

	guard := &Guard{
		connect: func(context.Context) (cluster, error) { return nil, errNotRunning },
		logger:  zap.NewNop(),
	}

	hold, err := guard.Enter(t.Context(), Shutdown)
	require.NoError(t, err)

	assert.Equal(t, t.Context(), hold.Context(t.Context()))

	hold.Release()
}

func TestCanceledRequestDoesNotStopTheNode(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)
		etcd.failing, etcd.quorum = true, false

		ctx, cancel := context.WithTimeout(t.Context(), patience/2)
		defer cancel()

		_, err := etcd.guard(1).Enter(ctx, Reboot)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestRequestCanceledDuringTheLastQuestionDoesNotStopTheNode(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)
		etcd.failing = true

		ctx, cancel := context.WithTimeout(t.Context(), patience+callTimeout/2)
		defer cancel()

		// the count has failed for so long that the guard asks every member on its own
		_, err := etcd.guard(1).Enter(ctx, Reboot)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestNodeStopsWhenEtcdAcceptsNoWrites(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)
		etcd.readOnly = true

		hold, err := etcd.guard(1).Enter(t.Context(), Reset(true, false))
		require.NoError(t, err)

		hold.Release()

		etcd.set(func() { etcd.down[2] = "no answer in 5s" })

		_, err = etcd.guard(1).Enter(t.Context(), Reboot)
		requireRefused(t, err, "cp-2 is down")
	})
}

func TestOtherNodesKnowAboutAForcedStop(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)

		// cp-2 is down, so cp-1 could not stop if it asked
		etcd.down[2] = "no answer in 5s"

		hold := etcd.guard(1).Announce(t.Context(), Shutdown)

		etcd.set(func() { delete(etcd.down, 2) })

		_, err := etcd.guard(2).Enter(t.Context(), Reboot)
		requireRefused(t, err, "cp-1 is about to shut down")

		hold.Release()

		assert.Empty(t, etcd.stopping())
	})
}

func TestForcedStopDoesNotWaitForEtcd(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(3)
		etcd.failing = true
		guard := etcd.guard(1)

		started := time.Now()

		guard.Announce(t.Context(), Shutdown).Release()
		assert.Equal(t, announceTimeout, time.Since(started))

		// another request is counting the members
		go guard.Enter(t.Context(), Reboot) //nolint:errcheck

		synctest.Wait()

		started = time.Now()

		guard.Announce(t.Context(), Shutdown).Release()
		assert.Zero(t, time.Since(started))
	})
}

func TestOldNoteOfThisNodeIsRemoved(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		etcd := newFakeEtcd(2)
		node := &fakeCluster{etcd: etcd, self: 1}

		_, err := node.Post(t.Context(), Note{Action: "reboot", MemberID: 1}, anyRevision)
		require.NoError(t, err)

		guard := etcd.guard(1)

		require.NoError(t, guard.forget(t.Context(), 1))
		assert.Empty(t, etcd.stopping())

		// the note of a stop which has just been permitted is not an old one
		hold, err := guard.Enter(t.Context(), Reboot)
		require.NoError(t, err)

		require.NoError(t, guard.forget(t.Context(), 1))
		assert.Len(t, etcd.stopping(), 1)

		hold.Release()
	})
}
