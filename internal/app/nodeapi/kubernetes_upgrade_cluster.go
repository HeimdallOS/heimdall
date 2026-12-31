// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/siderolabs/talos/pkg/cluster"
	k8sup "github.com/siderolabs/talos/pkg/cluster/kubernetes"
	k8s "github.com/siderolabs/talos/pkg/kubernetes"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

// localAPIDEndpoint is apid on the node nodeapi runs on. Its serving certificate always names
// 127.0.0.1, and apid listens on every address unless the node is in maintenance mode, when
// nodeapi does not serve the cluster API anyway.
const localAPIDEndpoint = "127.0.0.1"

// credentialsTimeout bounds reading the certificates and kubeconfig from the COSI state.
const credentialsTimeout = 10 * time.Second

// kubernetesUpgrader runs pkg/cluster/kubernetes, the code of talosctl upgrade-k8s, against the
// cluster; tests replace it.
type kubernetesUpgrader interface {
	// LowestVersion returns the lowest Kubernetes version the control plane components and
	// kube-proxy run.
	LowestVersion(ctx context.Context, log io.Writer) (string, error)
	// Upgrade upgrades the cluster, or only checks it with options.DryRun.
	Upgrade(ctx context.Context, options k8sup.UpgradeOptions) error
	// Close closes the connections the upgrader opened.
	Close() error
}

// clusterUpgrader is the kubernetesUpgrader of a control plane node.
type clusterUpgrader struct {
	cluster *upgradeCluster
}

func (s *Server) newClusterUpgrader(_ context.Context, endpoint string) (kubernetesUpgrader, error) {
	return clusterUpgrader{cluster: &upgradeCluster{creds: s.creds, endpoint: endpoint}}, nil
}

// LowestVersion implements kubernetesUpgrader.
func (u clusterUpgrader) LowestVersion(ctx context.Context, log io.Writer) (string, error) {
	version, err := k8sup.DetectLowestVersion(ctx, u.cluster, k8sup.UpgradeOptions{LogOutput: log})
	if err != nil {
		return "", fmt.Errorf("detecting the lowest Kubernetes version in the cluster: %w", err)
	}

	return version, nil
}

// Upgrade implements kubernetesUpgrader.
func (u clusterUpgrader) Upgrade(ctx context.Context, options k8sup.UpgradeOptions) error {
	return k8sup.Upgrade(ctx, u.cluster, options)
}

// Close implements kubernetesUpgrader.
func (u clusterUpgrader) Close() error {
	return errors.Join(u.cluster.Close(), u.cluster.K8sClose())
}

// upgradeCluster gives pkg/cluster/kubernetes the two clients an upgrade needs, built from the
// credentials a control plane node keeps in memory:
//
//   - a node API client of apid on this node, with the impersonator certificate apid forwards
//     requests with and the role os:admin in the metadata of every call, so that apid forwards
//     each call to the node it names as it forwards any request;
//   - a Kubernetes client through the cluster endpoint, because the upgrade restarts
//     kube-apiserver on this node, or through the endpoint the spec names, as talosctl
//     upgrade-k8s --endpoint does.
//
// It implements cluster.ClientProvider and cluster.K8sProvider.
type upgradeCluster struct {
	creds    *credentials
	endpoint string

	mu         sync.Mutex
	talos      *client.Client
	kubeconfig []byte
	helper     *k8s.Client
}

// Client returns the node API client. pkg/cluster/kubernetes closes it between steps, so a
// closed client is opened again.
func (c *upgradeCluster) Client(endpoints ...string) (*client.Client, error) {
	if len(endpoints) > 0 {
		return nil, fmt.Errorf("a Kubernetes upgrade in nodeapi reaches the nodes only through apid on its own node, not through %v", endpoints)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.talos != nil {
		return c.talos, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), credentialsTimeout)
	defer cancel()

	tlsConfig, err := c.creds.forwardTLS(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the node API client certificate for the Kubernetes upgrade: %w", err)
	}

	talos, err := client.New(ctx,
		client.WithEndpoints(localAPIDEndpoint),
		client.WithTLSConfig(tlsConfig),
		client.WithGRPCDialOptions(withRoles(role.MakeSet(role.Admin))...),
	)
	if err != nil {
		return nil, fmt.Errorf("connecting to apid on this node: %w", err)
	}

	c.talos = talos

	return talos, nil
}

// Close closes the node API client.
func (c *upgradeCluster) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.talos == nil {
		return nil
	}

	err := c.talos.Close()
	c.talos = nil

	if err != nil {
		return fmt.Errorf("closing the connection to apid: %w", err)
	}

	return nil
}

// Kubeconfig returns the admin kubeconfig with the cluster endpoint.
func (c *upgradeCluster) Kubeconfig(ctx context.Context) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.kubeconfig != nil {
		return c.kubeconfig, nil
	}

	kubeconfig, err := c.creds.clusterAdminKubeconfig(ctx)
	if err != nil {
		return nil, err
	}

	c.kubeconfig = []byte(kubeconfig)

	return c.kubeconfig, nil
}

// K8sRestConfig returns the configuration of the Kubernetes client. It sets no timeout of its
// own: the upgrade watches pods, and every call ends with the context of the upgrade.
func (c *upgradeCluster) K8sRestConfig(ctx context.Context) (*rest.Config, error) {
	kubeconfig, err := c.Kubeconfig(ctx)
	if err != nil {
		return nil, err
	}

	config, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("the admin kubeconfig of the node is invalid: %w", err)
	}

	config.UserAgent = "heimdall-nodeapi"

	if err = cluster.ApplyKubernetesEndpointOverride(config, c.endpoint); err != nil {
		return nil, fmt.Errorf("using the endpoint of the Kubernetes upgrade: %w", err)
	}

	return config, nil
}

// K8sClient returns the Kubernetes client.
func (c *upgradeCluster) K8sClient(ctx context.Context) (*kubernetes.Clientset, error) {
	helper, err := c.K8sHelper(ctx)
	if err != nil {
		return nil, err
	}

	return helper.Clientset, nil
}

// K8sHelper returns the Kubernetes client with the helpers pkg/cluster/kubernetes uses.
func (c *upgradeCluster) K8sHelper(ctx context.Context) (*k8s.Client, error) {
	c.mu.Lock()
	helper := c.helper
	c.mu.Unlock()

	if helper != nil {
		return helper, nil
	}

	config, err := c.K8sRestConfig(ctx)
	if err != nil {
		return nil, err
	}

	helper, err = k8s.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("creating the Kubernetes client for the upgrade: %w", err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.helper == nil {
		c.helper = helper
	}

	return c.helper, nil
}

// K8sClose closes the Kubernetes client.
func (c *upgradeCluster) K8sClose() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.helper == nil {
		return nil
	}

	err := c.helper.Close()
	c.helper = nil

	if err != nil {
		return fmt.Errorf("closing the Kubernetes client: %w", err)
	}

	return nil
}

// discoverKubernetesUpgrades reports whether nodeapi on another control plane node serves
// kubernetesupgrades with every verb this node serves, from the discovery document it returns.
func (s *Server) discoverKubernetesUpgrades(ctx context.Context, t target) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()

	resp, err := s.forward(ctx, t, &caller{}, role.Reader, http.MethodGet, "/apis/"+GroupVersion, nil, nil)
	if err != nil {
		return false, err
	}

	defer resp.Body.Close() //nolint:errcheck

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		return false, fmt.Errorf("reading the API discovery of node %s: %w", t.Name, err)
	}

	if resp.StatusCode != http.StatusOK {
		return false, remoteError(t, resp.StatusCode, raw)
	}

	var resources metav1.APIResourceList

	if err = json.Unmarshal(raw, &resources); err != nil {
		return false, fmt.Errorf("decoding the API discovery of node %s: %w", t.Name, err)
	}

	return servesKubernetesUpgrades(&resources), nil
}

// servesKubernetesUpgrades reports whether a discovery document lists kubernetesupgrades with
// every verb of this release.
func servesKubernetesUpgrades(resources *metav1.APIResourceList) bool {
	want := findKind(handwrittenKinds(), resourceKubernetesUpgrades).Verbs

	for _, r := range resources.APIResources {
		if r.Name != resourceKubernetesUpgrades {
			continue
		}

		for _, verb := range want {
			if !slices.Contains(r.Verbs, verb) {
				return false
			}
		}

		return true
	}

	return false
}
