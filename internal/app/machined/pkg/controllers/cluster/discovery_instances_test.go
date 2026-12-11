// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cluster

import (
	"net/netip"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
)

func TestInClusterEndpointFor(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		clusterEndpoint string
		expected        string
	}{
		{"https://10.5.0.1:6443", "10.5.0.1:3000"},
		{"https://cluster.example.com:6443", "cluster.example.com:3000"},
		{"https://[2001:db8::10]:6443", "[2001:db8::10]:3000"},
		{"https://:6443", ""},
	} {
		u, err := url.Parse(test.clusterEndpoint)
		assert.NoError(t, err)

		assert.Equal(t, test.expected, inClusterEndpointFor(u), test.clusterEndpoint)
	}

	assert.Empty(t, inClusterEndpointFor(nil))
}

func TestUsesInClusterDiscovery(t *testing.T) {
	t.Parallel()

	endpoints := []cluster.ServiceEndpoint{
		{Name: "default", Endpoint: "10.5.0.1:3000"},
	}

	assert.True(t, usesInClusterDiscovery(endpoints, "10.5.0.1:3000"))
	assert.False(t, usesInClusterDiscovery(endpoints, "10.5.0.2:3000"))
	assert.False(t, usesInClusterDiscovery(endpoints, ""))
	assert.False(t, usesInClusterDiscovery([]cluster.ServiceEndpoint{{Name: "default", Endpoint: "discovery.example.com:443"}}, "10.5.0.1:3000"))
}

func TestControlPlaneInstances(t *testing.T) {
	t.Parallel()

	affiliates := []*cluster.AffiliateSpec{
		{
			NodeID:      "cp1",
			MachineType: machine.TypeControlPlane,
			Addresses:   []netip.Addr{netip.MustParseAddr("10.5.0.2"), netip.MustParseAddr("fd00::2")},
		},
		{
			NodeID:      "cp2",
			MachineType: machine.TypeInit,
			Addresses:   []netip.Addr{netip.MustParseAddr("10.5.0.3")},
		},
		{
			// a control plane node whose address is the seed: the seed client already talks to it
			NodeID:      "cp-seed",
			MachineType: machine.TypeControlPlane,
			Addresses:   []netip.Addr{netip.MustParseAddr("10.5.0.50")},
		},
		{
			NodeID:      "worker",
			MachineType: machine.TypeWorker,
			Addresses:   []netip.Addr{netip.MustParseAddr("10.5.0.4")},
		},
		{
			// no addresses: nothing to connect to
			NodeID:      "cp-unknown",
			MachineType: machine.TypeControlPlane,
		},
	}

	etcdPeers := []netip.Addr{
		netip.MustParseAddr("10.5.0.2"), // known from an affiliate
		netip.MustParseAddr("fd00::2"),  // another address of a known affiliate
		netip.MustParseAddr("10.5.0.5"), // not reported by any discovery service yet
	}

	assert.Equal(t, map[string]string{
		"in-cluster/cp1":      "10.5.0.2:3000",
		"in-cluster/cp2":      "10.5.0.3:3000",
		"in-cluster/10.5.0.5": "10.5.0.5:3000",
	}, controlPlaneInstances(affiliates, etcdPeers, "10.5.0.50:3000"))

	assert.Equal(t, map[string]string{
		"in-cluster/fd00::5": "[fd00::5]:3000",
	}, controlPlaneInstances(nil, []netip.Addr{netip.MustParseAddr("fd00::5")}, "10.5.0.50:3000"))
}

func TestPeerURLAddr(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		peerURL  string
		expected string
	}{
		{"https://10.5.0.2:2380", "10.5.0.2"},
		{"https://[fd00::2]:2380", "fd00::2"},
		{"https://10.5.0.2", "10.5.0.2"},
		{"https://node1.example.com:2380", ""},
		{"::not a url", ""},
	} {
		addr, ok := peerURLAddr(test.peerURL)

		if test.expected == "" {
			assert.False(t, ok, test.peerURL)

			continue
		}

		assert.True(t, ok, test.peerURL)
		assert.Equal(t, test.expected, addr.String(), test.peerURL)
	}
}
