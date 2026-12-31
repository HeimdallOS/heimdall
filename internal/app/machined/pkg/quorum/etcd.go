// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package quorum

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/siderolabs/talos/internal/pkg/etcd"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	etcdres "github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/resources/v1alpha1"
)

const (
	// callTimeout bounds one call to etcd.
	callTimeout = 5 * time.Second
	// notePrefix is the prefix of the keys of the notes. The ID of the member follows.
	notePrefix = constants.EtcdRootTalosKey + ":stoppingMember:"
	// etcdServiceID is the ID of the etcd service of machined.
	etcdServiceID = "etcd"
)

// etcdCluster implements cluster with a client for all etcd members.
type etcdCluster struct {
	client *etcd.Client
	// memberID is the ID of the member on this node, or an empty string when it is not known.
	memberID string
	// clientURLs is where the member on this node answers. It is how the node finds its member in the
	// list when the ID is not known, because etcd on the node does not answer.
	clientURLs []string
}

// connect returns a client for the etcd cluster of this node. The error is errNotRunning when etcd
// does not run on this node.
func connect(ctx context.Context, st state.State) (cluster, error) {
	service, err := safe.StateGetByID[*v1alpha1.Service](ctx, st, etcdServiceID)
	if err != nil && !state.IsNotFoundError(err) {
		return nil, fmt.Errorf("reading the state of the etcd service: %w", err)
	}

	if service == nil || !service.TypedSpec().Running {
		return nil, errNotRunning
	}

	memberID, clientURLs, err := localMember(ctx, st)
	if err != nil {
		return nil, err
	}

	clientSpec, err := safe.StateGetByID[*etcdres.ClientSpec](ctx, st, etcdres.ClientSpecID)
	if err != nil {
		return nil, fmt.Errorf("reading the etcd client credentials: %w", err)
	}

	// the member on this node stops first, and a node which is not discovered yet still has the local one
	endpoints := slices.Concat(clientSpec.TypedSpec().ClusterEndpoints, clientSpec.TypedSpec().LocalEndpoints)

	client, err := etcd.NewClientFromSpec(ctx, clientSpec.TypedSpec(), endpoints)
	if err != nil {
		return nil, fmt.Errorf("creating an etcd client: %w", err)
	}

	return &etcdCluster{client: client, memberID: memberID, clientURLs: clientURLs}, nil
}

func localMember(ctx context.Context, st state.State) (memberID string, clientURLs []string, err error) {
	member, err := safe.StateGetByID[*etcdres.Member](ctx, st, etcdres.LocalMemberID)
	if err != nil && !state.IsNotFoundError(err) {
		return "", nil, fmt.Errorf("reading the ID of the etcd member: %w", err)
	}

	if member != nil {
		return member.TypedSpec().MemberID, nil, nil
	}

	spec, err := safe.StateGetByID[*etcdres.Spec](ctx, st, etcdres.SpecID)
	if err != nil {
		return "", nil, fmt.Errorf("reading the addresses of the etcd member: %w", err)
	}

	return "", etcd.FormatURLs(spec.TypedSpec().AdvertisedAddresses, constants.EtcdClientPort), nil
}

// Census implements the cluster interface.
//
// The notes are read before the members are asked. A node removes its note only after its etcd has
// stopped, so a node without a note is either up or does not answer any more.
func (c *etcdCluster) Census(ctx context.Context) (census, int64, error) {
	notes, revision, err := c.notes(ctx)
	if err != nil {
		return census{}, 0, err
	}

	voters, err := c.voters(ctx)
	if err != nil {
		return census{}, 0, err
	}

	result := census{voters: voters, notes: notes}

	for _, m := range voters {
		if c.isLocal(m) {
			result.self = m.ID
		}
	}

	others := slices.DeleteFunc(slices.Clone(voters), c.isLocal)
	result.down = c.findDown(ctx, others)

	return result, revision, nil
}

// HasQuorum implements the cluster interface.
func (c *etcdCluster) HasQuorum(ctx context.Context) bool {
	voters, err := c.voters(ctx, clientv3.WithSerializable())
	if err != nil {
		return false
	}

	return len(voters)-len(c.findDown(ctx, voters)) >= quorumOf(len(voters))
}

// Self implements the cluster interface.
func (c *etcdCluster) Self(ctx context.Context) (uint64, error) {
	voters, err := c.voters(ctx)
	if err != nil {
		return 0, err
	}

	for _, m := range voters {
		if c.isLocal(m) {
			return m.ID, nil
		}
	}

	return 0, nil
}

// Post implements the noteStore interface.
func (c *etcdCluster) Post(ctx context.Context, note Note, revision int64) (leaseID, error) {
	value, err := json.Marshal(note)
	if err != nil {
		return 0, fmt.Errorf("encoding the note of this node: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	lease, err := c.client.Grant(ctx, int64(noteTTL.Seconds()))
	if err != nil {
		return 0, fmt.Errorf("creating an etcd lease: %w", writeError(err))
	}

	txn := c.client.Txn(ctx)

	if revision != anyRevision {
		txn = txn.If(clientv3.Compare(clientv3.ModRevision(notePrefix).WithPrefix(), "<", revision+1))
	}

	resp, err := txn.Then(clientv3.OpPut(noteKey(note.MemberID), string(value), clientv3.WithLease(lease.ID))).Commit()
	if err != nil {
		return 0, fmt.Errorf("writing the note of this node to etcd: %w", writeError(err))
	}

	if !resp.Succeeded {
		return 0, errNotesChanged
	}

	return leaseID(lease.ID), nil
}

// writeError marks the error of an etcd which has no space left or whose data is corrupt.
func writeError(err error) error {
	if errors.Is(err, rpctypes.ErrNoSpace) || errors.Is(err, rpctypes.ErrCorrupt) {
		return fmt.Errorf("%w: %w", errReadOnly, err)
	}

	return err
}

// Renew implements the noteStore interface.
func (c *etcdCluster) Renew(ctx context.Context, lease leaseID) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	_, err := c.client.KeepAliveOnce(ctx, clientv3.LeaseID(lease))
	if errors.Is(err, rpctypes.ErrLeaseNotFound) {
		return errNoteExpired
	}

	if err != nil {
		return fmt.Errorf("renewing the etcd lease: %w", err)
	}

	return nil
}

// Withdraw implements the noteStore interface.
func (c *etcdCluster) Withdraw(ctx context.Context, memberID uint64) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	if _, err := c.client.Delete(ctx, noteKey(memberID)); err != nil {
		return fmt.Errorf("deleting the note of member %s from etcd: %w", etcdres.FormatMemberID(memberID), err)
	}

	return nil
}

// Close implements the cluster interface.
func (c *etcdCluster) Close() error {
	if err := c.client.Close(); err != nil {
		return fmt.Errorf("closing the etcd client: %w", err)
	}

	return nil
}

func noteKey(memberID uint64) string {
	return notePrefix + etcdres.FormatMemberID(memberID)
}

func (c *etcdCluster) isLocal(m Member) bool {
	if c.memberID != "" {
		return c.memberID == etcdres.FormatMemberID(m.ID)
	}

	return slices.ContainsFunc(m.ClientURLs, func(url string) bool { return slices.Contains(c.clientURLs, url) })
}

// notes returns the notes of all nodes and the revision of etcd at which they were read.
func (c *etcdCluster) notes(ctx context.Context) (map[uint64]Note, int64, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	resp, err := c.client.Get(ctx, notePrefix, clientv3.WithPrefix())
	if err != nil {
		return nil, 0, fmt.Errorf("reading the notes of the stopping nodes from etcd: %w", err)
	}

	notes := make(map[uint64]Note, len(resp.Kvs))

	for _, kv := range resp.Kvs {
		id, err := etcdres.ParseMemberID(strings.TrimPrefix(string(kv.Key), notePrefix))
		if err != nil {
			return nil, 0, fmt.Errorf("reading the etcd key %q: %w", kv.Key, err)
		}

		note := Note{MemberID: id}

		if err = json.Unmarshal(kv.Value, &note); err != nil {
			return nil, 0, fmt.Errorf("decoding the etcd key %q: %w", kv.Key, err)
		}

		notes[id] = note
	}

	return notes, resp.Header.GetRevision(), nil
}

func (c *etcdCluster) voters(ctx context.Context, opts ...clientv3.OpOption) ([]Member, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	resp, err := c.client.MemberList(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("listing the etcd members: %w", err)
	}

	voters := make([]Member, 0, len(resp.Members))

	for _, m := range resp.Members {
		if m.GetIsLearner() {
			// a learner does not vote
			continue
		}

		name := m.GetName()
		if name == "" {
			name = "member " + etcdres.FormatMemberID(m.GetID())
		}

		voters = append(voters, Member{ID: m.GetID(), Name: name, ClientURLs: m.GetClientURLs()})
	}

	return voters, nil
}

// findDown asks the members for their status and returns the reasons of those which are down.
func (c *etcdCluster) findDown(ctx context.Context, members []Member) map[uint64]string {
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		down = map[uint64]string{}
	)

	for _, m := range members {
		wg.Go(func() {
			if err := c.probe(ctx, m); err != nil {
				mu.Lock()
				defer mu.Unlock()

				down[m.ID] = err.Error()
			}
		})
	}

	wg.Wait()

	return down
}

// probe returns an error when the member does not take part in the quorum. One address which answers
// is enough.
func (c *etcdCluster) probe(ctx context.Context, m Member) error {
	if len(m.ClientURLs) == 0 {
		return errors.New("its etcd has not started yet")
	}

	var errs error

	for _, url := range m.ClientURLs {
		err := c.probeURL(ctx, url)
		if err == nil {
			return nil
		}

		errs = errors.Join(errs, err)
	}

	return errs
}

func (c *etcdCluster) probeURL(ctx context.Context, url string) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	resp, err := c.client.Status(ctx, url)

	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("no answer in %s", callTimeout)
	case err != nil:
		return fmt.Errorf("asking %s: %w", url, err)
	case resp.Leader == 0:
		return errors.New("its etcd has no leader")
	default:
		return nil
	}
}
