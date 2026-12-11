// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cluster

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"sync"
	"time"

	"go.uber.org/zap"

	etcdclient "github.com/siderolabs/talos/internal/pkg/etcd"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
)

const (
	// etcdPeerRefreshInterval is how often a control plane node reads the etcd member list
	// to find the discovery services of other control plane nodes.
	etcdPeerRefreshInterval = time.Minute

	// etcdPeerListTimeout bounds one read of the etcd member list.
	etcdPeerListTimeout = 10 * time.Second
)

// EtcdPeerLister returns the addresses of the etcd members of the cluster.
type EtcdPeerLister func(ctx context.Context, spec *etcd.ClientSpecSpec) ([]netip.Addr, error)

// listEtcdPeers reads the member list from the local etcd member and returns the hosts of
// the peer URLs of every member.
func listEtcdPeers(ctx context.Context, spec *etcd.ClientSpecSpec) ([]netip.Addr, error) {
	client, err := etcdclient.NewClientFromSpec(ctx, spec, spec.LocalEndpoints)
	if err != nil {
		return nil, err
	}

	defer client.Close() //nolint:errcheck

	resp, err := client.MemberList(ctx)
	if err != nil {
		return nil, fmt.Errorf("error listing etcd members: %w", err)
	}

	var peers []netip.Addr

	for _, member := range resp.Members {
		for _, peerURL := range member.PeerURLs {
			if addr, ok := peerURLAddr(peerURL); ok {
				peers = append(peers, addr)

				break
			}
		}
	}

	slices.SortFunc(peers, func(a, b netip.Addr) int { return a.Compare(b) })

	return slices.Compact(peers), nil
}

// peerURLAddr returns the IP address in an etcd peer URL such as https://10.5.0.2:2380.
func peerURLAddr(peerURL string) (netip.Addr, bool) {
	u, err := url.Parse(peerURL)
	if err != nil {
		return netip.Addr{}, false
	}

	host, _, err := net.SplitHostPort(u.Host)
	if err != nil {
		host = u.Host
	}

	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}

	return addr.Unmap(), true
}

// etcdPeerWatcher reads the etcd member list periodically on control plane nodes, so that a
// node registers with the discovery service of every control plane node even before a
// discovery service reports that node.
type etcdPeerWatcher struct {
	list   EtcdPeerLister
	notify chan<- struct{}

	mu    sync.Mutex
	spec  *etcd.ClientSpecSpec
	peers []netip.Addr

	kick chan struct{}
}

func newEtcdPeerWatcher(list EtcdPeerLister, notify chan<- struct{}) *etcdPeerWatcher {
	return &etcdPeerWatcher{
		list:   list,
		notify: notify,
		kick:   make(chan struct{}, 1),
	}
}

// SetSpec sets the etcd client settings; nil stops reading the member list and forgets the peers.
func (w *etcdPeerWatcher) SetSpec(spec *etcd.ClientSpecSpec) {
	w.mu.Lock()
	changed := (w.spec == nil) != (spec == nil)
	w.spec = spec

	if spec == nil {
		w.peers = nil
	}
	w.mu.Unlock()

	if changed && spec != nil {
		select {
		case w.kick <- struct{}{}:
		default:
		}
	}
}

// Peers returns the addresses of the etcd members read last.
func (w *etcdPeerWatcher) Peers() []netip.Addr {
	w.mu.Lock()
	defer w.mu.Unlock()

	return slices.Clone(w.peers)
}

// Run reads the member list until ctx is canceled.
func (w *etcdPeerWatcher) Run(ctx context.Context, logger *zap.Logger) {
	ticker := time.NewTicker(etcdPeerRefreshInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-w.kick:
		}

		w.refresh(ctx, logger)
	}
}

func (w *etcdPeerWatcher) refresh(ctx context.Context, logger *zap.Logger) {
	w.mu.Lock()
	spec := w.spec
	w.mu.Unlock()

	if spec == nil {
		return
	}

	listCtx, cancel := context.WithTimeout(ctx, etcdPeerListTimeout)
	defer cancel()

	peers, err := w.list(listCtx, spec)
	if err != nil {
		// etcd is not running yet, or it has no quorum: keep the peers read last
		logger.Debug("failed to read the etcd member list for the discovery service instances", zap.Error(err))

		return
	}

	w.mu.Lock()
	changed := !slices.Equal(peers, w.peers) && w.spec != nil

	if changed {
		w.peers = peers
	}
	w.mu.Unlock()

	if changed {
		select {
		case w.notify <- struct{}{}:
		default:
		}
	}
}
