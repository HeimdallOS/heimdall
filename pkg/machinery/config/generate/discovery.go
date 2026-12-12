// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package generate

import (
	"fmt"
	"net"
	"net/url"
	"strconv"

	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// WithInClusterDiscovery points the nodes at the discovery service on the control plane
// of the cluster instead of the hosted service at constants.DefaultDiscoveryServiceEndpoint.
//
// The endpoint is the host of the cluster endpoint on constants.DiscoveryServicePort.
//
// TODO(HeimdallOS/heimdall#25): make this the default once the HeimdallOS image runs the
// discovery service on control plane nodes. Until then a cluster generated with this
// option needs a discovery service on that address, for example the static pod from
// HeimdallOS/discovery-service docs/talos-in-cluster.md.
func WithInClusterDiscovery(enabled bool) Option {
	return func(o *Options) error {
		o.InClusterDiscovery = enabled

		return nil
	}
}

// InClusterDiscoveryEndpoint returns the URL of the discovery service that runs on the
// control plane of the cluster with the given cluster endpoint, for example
// https://10.5.0.50:3000/ for the cluster endpoint https://10.5.0.50:6443.
func InClusterDiscoveryEndpoint(controlPlaneEndpoint string) (*url.URL, error) {
	endpointURL, err := url.Parse(controlPlaneEndpoint)
	if err != nil {
		return nil, fmt.Errorf("error parsing the cluster endpoint %q: %w", controlPlaneEndpoint, err)
	}

	host := endpointURL.Hostname()
	if host == "" {
		return nil, fmt.Errorf("the cluster endpoint %q has no host to run the in-cluster discovery service on", controlPlaneEndpoint)
	}

	return &url.URL{
		Scheme: "https",
		Host:   net.JoinHostPort(host, strconv.Itoa(constants.DiscoveryServicePort)),
		Path:   "/",
	}, nil
}

// discoveryServiceEndpoint returns the discovery service endpoint written to generated configs.
func (in *Input) discoveryServiceEndpoint() (*url.URL, error) {
	if in.Options.InClusterDiscovery {
		return InClusterDiscoveryEndpoint(in.ControlPlaneEndpoint)
	}

	endpoint, err := url.Parse(constants.DefaultDiscoveryServiceEndpoint)
	if err != nil {
		return nil, fmt.Errorf("parsing the default discovery service endpoint: %w", err)
	}

	return endpoint, nil
}
