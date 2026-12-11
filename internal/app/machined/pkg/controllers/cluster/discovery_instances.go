// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cluster

import (
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
)

// inClusterInstancePrefix starts the names of the discovery clients that talk to the
// discovery service of one control plane node directly.
const inClusterInstancePrefix = "in-cluster/"

// inClusterEndpoint returns the endpoint (host:port) of the in-cluster discovery service
// for the cluster endpoint of the machine configuration: the host of the cluster endpoint
// on constants.DiscoveryServicePort. It returns an empty string if the configuration has no
// cluster endpoint.
func inClusterEndpoint(cfg config.Config) string {
	if cfg == nil || cfg.K8sClusterConfig() == nil {
		return ""
	}

	return inClusterEndpointFor(cfg.K8sClusterConfig().ClusterEndpoint())
}

func inClusterEndpointFor(clusterEndpoint *url.URL) string {
	if clusterEndpoint == nil || clusterEndpoint.Hostname() == "" {
		return ""
	}

	return net.JoinHostPort(clusterEndpoint.Hostname(), strconv.Itoa(constants.DiscoveryServicePort))
}

// usesInClusterDiscovery reports whether one of the configured discovery service endpoints
// is the in-cluster endpoint.
//
// HeimdallOS derives the use of the in-cluster discovery service from the endpoint instead of
// a separate switch: a configuration that points the nodes elsewhere does not run it.
func usesInClusterDiscovery(endpoints []cluster.ServiceEndpoint, inCluster string) bool {
	if inCluster == "" {
		return false
	}

	return slices.ContainsFunc(endpoints, func(endpoint cluster.ServiceEndpoint) bool {
		return endpoint.Endpoint == inCluster
	})
}

// instanceEndpoint returns the endpoint of the discovery service on a node with the given address.
func instanceEndpoint(addr netip.Addr) string {
	return netip.AddrPortFrom(addr, constants.DiscoveryServicePort).String()
}

// controlPlaneInstances returns the discovery services that a node registers with in addition
// to the configured in-cluster endpoint: one per control plane node, keyed by client name.
//
// The instances come from two sources. Affiliates of the control plane machine type name
// the node ID and the addresses of a control plane node; the first address is used. The
// etcd peers, known on control plane nodes, name control plane nodes that no discovery
// service has reported yet.
//
// An instance at the address of the seed endpoint is left out, as the seed client
// already talks to it.
func controlPlaneInstances(affiliates []*cluster.AffiliateSpec, etcdPeers []netip.Addr, seed string) map[string]string {
	result := map[string]string{}
	known := map[netip.Addr]struct{}{}

	add := func(name string, addr netip.Addr) {
		known[addr] = struct{}{}

		endpoint := instanceEndpoint(addr)
		if endpoint == seed {
			return
		}

		result[inClusterInstancePrefix+name] = endpoint
	}

	for _, affiliate := range affiliates {
		if !affiliate.MachineType.IsControlPlane() {
			continue
		}

		if affiliate.NodeID == "" || len(affiliate.Addresses) == 0 {
			continue
		}

		add(affiliate.NodeID, affiliate.Addresses[0])

		for _, addr := range affiliate.Addresses[1:] {
			known[addr] = struct{}{}
		}
	}

	for _, addr := range etcdPeers {
		if _, ok := known[addr]; ok {
			continue
		}

		add(addr.String(), addr)
	}

	return result
}
