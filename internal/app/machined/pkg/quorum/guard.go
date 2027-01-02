// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package quorum

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cosi-project/runtime/pkg/state"
	"go.uber.org/zap"

	"github.com/siderolabs/talos/internal/pkg/etcd"
)

const (
	// patience is how long the guard tries to count the members. It is longer than the election of a
	// new etcd leader, during which etcd has no quorum for a moment.
	patience = 10 * time.Second
	// retryInterval is the pause between two attempts.
	retryInterval = time.Second
	// announceTimeout is how long a node which stops in any case tries to tell the others about it.
	announceTimeout = 3 * time.Second
)

var (
	// errNotRunning is returned when there is no etcd on this node which could stop.
	errNotRunning = errors.New("etcd does not run on this node")
	// errNotesChanged is returned when another node has written its note since the members were counted.
	errNotesChanged = errors.New("another node is stopping at the same time")
	// errNoteExpired is returned when etcd has already dropped the note of this node.
	errNoteExpired = errors.New("the note has expired")
	// errReadOnly is returned when etcd answers, but an alarm makes it refuse every write.
	errReadOnly = errors.New("etcd accepts no writes")
)

// RefusedError says why the node does not stop.
type RefusedError struct {
	// Action is the name of the refused action.
	Action string
	// Reason is a full clause without a period at the end.
	Reason string
}

// Error implements the error interface.
func (e *RefusedError) Error() string {
	return fmt.Sprintf("refusing to %s: %s", e.Action, e.Reason)
}

// cluster is the etcd cluster as the guard needs it.
type cluster interface {
	noteStore

	// Census counts the members. It also returns the revision of etcd at which it has read the notes.
	Census(ctx context.Context) (census, int64, error)
	// HasQuorum asks every member on its own, so it has an answer when etcd has no quorum.
	HasQuorum(ctx context.Context) bool
	// Self returns the ID of the member on this node, or zero when it has no vote.
	Self(ctx context.Context) (uint64, error)
	Close() error
}

// Guard decides if this node may stop its etcd member.
type Guard struct {
	state   state.State
	connect func(ctx context.Context) (cluster, error)
	logger  *zap.Logger

	// mu makes the requests to this node take turns. It is held while etcd is asked.
	mu sync.Mutex
	// posted is the note of this node, shared by all requests which are in progress.
	posted *postedNote
}

// NewGuard returns a guard which reads the etcd credentials from the state of machined.
func NewGuard(st state.State, logger *zap.Logger) *Guard {
	return &Guard{
		state:   st,
		connect: func(ctx context.Context) (cluster, error) { return connect(ctx, st) },
		logger:  logger,
	}
}

// Hold is the permission to stop the node. The zero value and nil are valid.
type Hold struct {
	guard *Guard
	note  *postedNote
	once  sync.Once
}

// Enter asks for the permission to stop etcd on this node, and tells the other nodes about it.
//
// The error is a RefusedError when etcd would lose its quorum. The caller must release the hold when
// the node has stopped or when it stays up after all.
func (g *Guard) Enter(ctx context.Context, action Action) (*Hold, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	// the connection outlives the request, because the note is renewed until etcd has stopped
	etcdCluster, err := g.connect(context.WithoutCancel(ctx))
	if errors.Is(err, errNotRunning) {
		// a worker, or a control plane node which adds nothing to the quorum at the moment
		return &Hold{}, nil
	}

	if err != nil {
		g.logger.Warn("not counting the etcd members before the node stops", zap.String("action", action.Name), zap.Error(err))

		return &Hold{}, nil
	}

	note, err := g.decide(ctx, etcdCluster, action)

	if note == nil || note.cluster != etcdCluster {
		// nobody uses this connection: there is no note, or an earlier request has posted it
		g.closeCluster(etcdCluster)
	}

	if err != nil {
		return nil, err
	}

	if note != nil {
		note.holds++
	}

	return &Hold{guard: g, note: note}, nil
}

// Announce tells the other nodes that this node stops, and does not ask if it may. It is for a request
// which goes ahead even if etcd loses its quorum: the others still have to count this node as gone.
//
// Such a request has to work without etcd, so Announce gives up soon and never fails.
func (g *Guard) Announce(ctx context.Context, action Action) *Hold {
	if !g.mu.TryLock() {
		// another request to this node is asking etcd, which can take longer than this one may wait
		return &Hold{}
	}

	defer g.mu.Unlock()

	if g.posted == nil {
		if err := g.announce(ctx, action); err != nil {
			g.logger.Warn("the other nodes do not know that this node is about to stop", zap.String("action", action.Name), zap.Error(err))
		}
	}

	if g.posted == nil {
		return &Hold{}
	}

	g.posted.holds++

	return &Hold{guard: g, note: g.posted}
}

func (g *Guard) announce(ctx context.Context, action Action) error {
	etcdCluster, err := g.connect(context.WithoutCancel(ctx))
	if errors.Is(err, errNotRunning) {
		return nil
	}

	if err != nil {
		return err
	}

	callCtx, cancel := context.WithTimeout(ctx, announceTimeout)
	defer cancel()

	self, err := etcdCluster.Self(callCtx)
	if err != nil || self == 0 {
		g.closeCluster(etcdCluster)

		return err
	}

	note := Note{Action: action.Name, MemberID: self}

	lease, err := etcdCluster.Post(callCtx, note, anyRevision)
	if err != nil {
		g.closeCluster(etcdCluster)

		return err
	}

	g.posted = startRenewing(context.WithoutCancel(ctx), etcdCluster, note, lease, g.logger)

	return nil
}

// decide counts the members until it has an answer. It returns no note when the node may stop
// without one.
func (g *Guard) decide(ctx context.Context, etcdCluster cluster, action Action) (*postedNote, error) {
	started := time.Now()

	for {
		note, err := g.countAndPost(ctx, etcdCluster, action)

		var refused *RefusedError

		switch {
		case err == nil, errors.As(err, &refused):
			return note, err
		case time.Since(started) >= patience:
			return nil, g.decideWithoutCount(ctx, etcdCluster, action, err)
		case errors.Is(err, errNotesChanged):
			// the other node was faster, so count again with its note
			continue
		}

		select {
		case <-ctx.Done():
			return nil, canceledError(ctx, action, err)
		case <-time.After(retryInterval):
		}
	}
}

// countAndPost makes one attempt to count the members and to post the note.
func (g *Guard) countAndPost(ctx context.Context, etcdCluster cluster, action Action) (*postedNote, error) {
	count, revision, err := etcdCluster.Census(ctx)
	if err != nil {
		return nil, err
	}

	result := count.judge(action)

	if result.refusal != "" {
		return nil, &RefusedError{Action: action.Name, Reason: result.refusal}
	}

	if result.warning != "" {
		g.logger.Warn("etcd loses its quorum while this node is down", zap.String("action", action.Name), zap.String("reason", result.warning))
	}

	if result.exempt {
		return nil, nil
	}

	if g.posted != nil {
		return g.posted, nil
	}

	note := Note{Action: action.Name, MemberID: count.self}

	lease, err := etcdCluster.Post(ctx, note, revision)
	if errors.Is(err, errReadOnly) {
		// people stop nodes to repair such an etcd, and the count has shown that it keeps its quorum
		g.logger.Warn("the other nodes do not know that this node is about to stop", zap.String("action", action.Name), zap.Error(err))

		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	g.posted = startRenewing(context.WithoutCancel(ctx), etcdCluster, note, lease, g.logger)

	return g.posted, nil
}

// decideWithoutCount decides when etcd did not answer in time. Without a quorum there is nothing to
// protect, and stopping the node may be a part of the repair.
func (g *Guard) decideWithoutCount(ctx context.Context, etcdCluster cluster, action Action, cause error) error {
	hasQuorum := etcdCluster.HasQuorum(ctx)

	if ctx.Err() != nil {
		// no member answers a canceled request, which says nothing about the quorum
		return canceledError(ctx, action, cause)
	}

	if hasQuorum {
		return &RefusedError{
			Action: action.Name,
			Reason: fmt.Sprintf("etcd has a quorum, but did not answer in time to count its members (%s)", cause),
		}
	}

	g.logger.Warn("etcd has no quorum already, so the node does not protect it", zap.String("action", action.Name), zap.Error(cause))

	return nil
}

func canceledError(ctx context.Context, action Action, cause error) error {
	return fmt.Errorf("counting the etcd members before the node can %s: %w", action.Name, errors.Join(ctx.Err(), cause))
}

// ForgetOldNote removes the note which this node left behind when it stopped. It waits until etcd
// runs on this node, and returns when the note is gone or the context is canceled.
//
// Without it, the note would block the other nodes until it expires.
func (g *Guard) ForgetOldNote(ctx context.Context) {
	for {
		memberID, err := etcd.GetLocalMemberID(ctx, g.state)
		if err == nil {
			err = g.forget(ctx, memberID)
		}

		if err == nil {
			return
		}

		g.logger.Debug("cannot remove the old etcd note of this node yet", zap.Error(err))

		select {
		case <-ctx.Done():
			return
		case <-time.After(retryInterval):
		}
	}
}

func (g *Guard) forget(ctx context.Context, memberID uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.posted != nil {
		// the node is about to stop again, and this note is a new one
		return nil
	}

	etcdCluster, err := g.connect(ctx)
	if err != nil {
		return err
	}

	defer g.closeCluster(etcdCluster)

	return etcdCluster.Withdraw(ctx, memberID)
}

func (g *Guard) closeCluster(etcdCluster cluster) {
	if err := etcdCluster.Close(); err != nil {
		g.logger.Debug("an etcd connection stays open", zap.Error(err))
	}
}

// Release gives the permission back. The note goes away with the last hold.
func (h *Hold) Release() {
	if h == nil || h.note == nil {
		return
	}

	h.once.Do(func() {
		h.guard.mu.Lock()
		defer h.guard.mu.Unlock()

		h.note.holds--

		if h.note.holds == 0 {
			h.guard.withdraw(h.note)
		}
	})
}

type holdKey struct{}

// Context returns a context which carries the hold to the tasks which stop the node.
func (h *Hold) Context(ctx context.Context) context.Context {
	if h == nil || h.note == nil {
		return ctx
	}

	return context.WithValue(ctx, holdKey{}, h)
}

// EtcdStopped tells the other nodes that etcd on this node has stopped, so that they count its member
// as down instead of waiting for the note to expire. It does not block, as the node is going down.
func EtcdStopped(ctx context.Context) {
	h, ok := ctx.Value(holdKey{}).(*Hold)
	if !ok {
		return
	}

	go func() {
		h.guard.mu.Lock()
		defer h.guard.mu.Unlock()

		h.guard.withdraw(h.note)
	}()
}

// withdraw removes the note from etcd unless it has been removed before.
func (g *Guard) withdraw(note *postedNote) {
	if g.posted != note {
		return
	}

	g.posted = nil

	note.withdraw()
	g.closeCluster(note.cluster)
}
