// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package generate

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// WithInClusterDiscovery points the nodes at the discovery service on the control plane
// of the cluster, which control plane nodes of HeimdallOS run as the discoveryd service.
//
// The endpoint is the host of the cluster endpoint on constants.DiscoveryServicePort.
// It is the default. When disabled, the endpoint is constants.DefaultDiscoveryServiceEndpoint;
// that is empty in HeimdallOS, so the discovery service registry is left out.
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
	toParse := controlPlaneEndpoint

	// an endpoint given as a bare host, such as cluster.example.com or 10.5.0.50:6443, has no scheme
	if !strings.Contains(toParse, "://") {
		toParse = "https://" + toParse
	}

	endpointURL, err := url.Parse(toParse)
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
	if in.useInClusterDiscovery() {
		return InClusterDiscoveryEndpoint(in.ControlPlaneEndpoint)
	}

	endpoint, err := url.Parse(constants.DefaultDiscoveryServiceEndpoint)
	if err != nil {
		return nil, fmt.Errorf("parsing the default discovery service endpoint: %w", err)
	}

	return endpoint, nil
}

// useInClusterDiscovery requires a Kubernetes control plane endpoint. A node
// without Kubernetes has no endpoint on which to discover the service.
func (in *Input) useInClusterDiscovery() bool {
	return in.Options.InClusterDiscovery && !in.Options.VersionContract.KubernetesDisabled()
}
