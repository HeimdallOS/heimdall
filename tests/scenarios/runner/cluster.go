// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v4"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/provision"
)

// Node is one node of the cluster under test.
type Node struct {
	// Alias is the name scenarios use: cp-1, cp-2, worker-1 and so on.
	Alias string `yaml:"alias"`
	// Name is the host name of the node.
	Name string `yaml:"name"`
	Role string `yaml:"role"`
	IP   string `yaml:"ip"`
	// APIPort is the port of the power API of the QEMU launcher; zero when
	// the runner cannot switch the node off and on.
	APIPort int `yaml:"-"`
}

// ControlPlane reports whether the node runs the control plane.
func (n *Node) ControlPlane() bool { return n.Role == "controlplane" }

// AttachFile describes a cluster that the runner did not create, such as the
// long-lived stand shared with the red-team harness.
type AttachFile struct {
	Talosconfig string `yaml:"talosconfig"`
	Kubeconfig  string `yaml:"kubeconfig"`
	// QEMU names the provisioner state of the cluster, when it was created by
	// talosctl cluster create on this host; it enables power and network faults.
	QEMU *struct {
		State string `yaml:"state"`
		Name  string `yaml:"name"`
	} `yaml:"qemu"`
	Nodes []*Node `yaml:"nodes"`
}

// Cluster is the cluster a scenario runs on.
type Cluster struct {
	Name        string
	StateDir    string
	Talosconfig string
	Kubeconfig  string
	Nodes       []*Node
	Gateway     string
	CIDR        string
	// Owned is true when the runner created the cluster and destroys it at the end.
	Owned bool
	// QEMU is true when the nodes are QEMU machines on this host.
	QEMU bool

	kube    *kubernetes.Clientset
	restCfg *rest.Config
	// direct holds one client per control plane node, connected to its API
	// server without the load balancer.
	direct map[string]*kubernetes.Clientset

	mu      sync.Mutex
	clients map[string]*client.Client
}

// Node returns the node with the given alias, host name or address.
func (c *Cluster) Node(ref string) (*Node, error) {
	for _, n := range c.Nodes {
		if n.Alias == ref || n.Name == ref || n.IP == ref {
			return n, nil
		}
	}

	return nil, fmt.Errorf("the cluster has no node %q; it has %s", ref, strings.Join(c.aliases(), ", "))
}

func (c *Cluster) aliases() []string {
	out := make([]string, 0, len(c.Nodes))
	for _, n := range c.Nodes {
		out = append(out, n.Alias)
	}

	return out
}

// ControlPlanes returns the control plane nodes.
func (c *Cluster) ControlPlanes() []*Node {
	return slices.DeleteFunc(slices.Clone(c.Nodes), func(n *Node) bool { return !n.ControlPlane() })
}

// Workers returns the worker nodes.
func (c *Cluster) Workers() []*Node {
	return slices.DeleteFunc(slices.Clone(c.Nodes), func(n *Node) bool { return n.ControlPlane() })
}

// IPs returns the addresses of nodes.
func IPs(nodes []*Node) []string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.IP)
	}

	return out
}

// Talos returns a client of the node API connected straight to the node, so
// that a partition or a dead node elsewhere does not affect it.
func (c *Cluster) Talos(ctx context.Context, n *Node) (*client.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if cl, ok := c.clients[n.IP]; ok {
		return cl, nil
	}

	cl, err := client.New(ctx, client.WithConfigFromFile(c.Talosconfig), client.WithEndpoints(n.IP))
	if err != nil {
		return nil, fmt.Errorf("cannot create a node API client for %s: %w", n.Alias, err)
	}

	if c.clients == nil {
		c.clients = map[string]*client.Client{}
	}

	c.clients[n.IP] = cl

	return cl, nil
}

// connectKubernetes builds the Kubernetes client from the kubeconfig.
func (c *Cluster) connectKubernetes() error {
	cfg, err := clientcmd.BuildConfigFromFlags("", c.Kubeconfig)
	if err != nil {
		return fmt.Errorf("cannot read the kubeconfig %s: %w", c.Kubeconfig, err)
	}

	cfg.Timeout = 10 * time.Second
	cfg.QPS = 50
	cfg.Burst = 100

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("creating the Kubernetes client from %s: %w", c.Kubeconfig, err)
	}

	c.restCfg = cfg
	c.kube = cs

	return nil
}

// directClient returns a client of the API server on one control plane node.
func (c *Cluster) directClient(n *Node) (*kubernetes.Clientset, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if cs, ok := c.direct[n.IP]; ok {
		return cs, nil
	}

	u, err := url.Parse(c.restCfg.Host)
	if err != nil {
		return nil, fmt.Errorf("API server address %q in %s: %w", c.restCfg.Host, c.Kubeconfig, err)
	}

	port := u.Port()
	if port == "" {
		port = "6443"
	}

	cfg := rest.CopyConfig(c.restCfg)
	cfg.Host = "https://" + net.JoinHostPort(n.IP, port)
	cfg.Timeout = 2 * time.Second

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("creating the Kubernetes client of %s: %w", n.Alias, err)
	}

	if c.direct == nil {
		c.direct = map[string]*kubernetes.Clientset{}
	}

	c.direct[n.IP] = cs

	return cs, nil
}

// power calls the power API of the QEMU launcher of a node.
func (c *Cluster) power(ctx context.Context, n *Node, action string) error {
	if !c.QEMU || n.APIPort == 0 {
		return fmt.Errorf("node %s is not a QEMU machine on this host, so the runner cannot %s it", n.Alias, action)
	}

	endpoint := fmt.Sprintf("http://%s/%s", hostPort(c.Gateway, n.APIPort), action)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, http.NoBody)
	if err != nil {
		return fmt.Errorf("power API request %s: %w", endpoint, err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("power API of %s: %w", n.Alias, err)
	}

	defer resp.Body.Close() //nolint:errcheck

	body, _ := io.ReadAll(resp.Body) //nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("power API of %s answered %s to %s: %s", n.Alias, resp.Status, action, body)
	}

	return nil
}

func hostPort(host string, port int) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]:" + strconv.Itoa(port)
	}

	return host + ":" + strconv.Itoa(port)
}

// diskPath returns the path of the system disk image of a QEMU node.
func (c *Cluster) diskPath(n *Node) string {
	return filepath.Join(c.StateDir, c.Name, n.Name+"-0.disk")
}

// loadQEMUState fills the nodes, gateway and power ports from the state
// that talosctl cluster create wrote.
func (c *Cluster) loadQEMUState(ctx context.Context) error {
	st, err := provision.ReadState(ctx, c.Name, c.StateDir)
	if err != nil {
		return fmt.Errorf("cannot read the state of cluster %q in %s: %w", c.Name, c.StateDir, err)
	}

	info := st.Info()
	if len(info.Network.GatewayAddrs) == 0 {
		return fmt.Errorf("the state of cluster %q has no gateway address", c.Name)
	}

	c.Gateway = info.Network.GatewayAddrs[0].String()
	if len(info.Network.CIDRs) > 0 {
		c.CIDR = info.Network.CIDRs[0].String()
	}

	c.QEMU = true

	byIP := map[string]*Node{}
	for _, n := range c.Nodes {
		byIP[n.IP] = n
	}

	var cps, workers int

	nodes := slices.Clone(info.Nodes)
	slices.SortFunc(nodes, func(a, b provision.NodeInfo) int { return a.IPs[0].Compare(b.IPs[0]) })

	for _, ni := range nodes {
		ip := ni.IPs[0].String()

		n, ok := byIP[ip]
		if !ok {
			n = &Node{IP: ip, Name: ni.Name}

			if ni.Type.IsControlPlane() {
				cps++
				n.Role, n.Alias = "controlplane", fmt.Sprintf("cp-%d", cps)
			} else {
				workers++
				n.Role, n.Alias = "worker", fmt.Sprintf("worker-%d", workers)
			}

			c.Nodes = append(c.Nodes, n)
		}

		n.Name = ni.Name
		n.APIPort = ni.APIPort
	}

	return nil
}

// readStandFile fills an attach file from stand.json of the security stand,
// which describes a cluster by its node addresses and keeps the credentials
// in creds/ and the QEMU state in clusters/ next to it.
func readStandFile(path string, raw []byte, af *AttachFile) {
	var stand struct {
		Cluster       string   `yaml:"cluster"`
		ControlPlanes []string `yaml:"controlplanes"`
		Workers       []string `yaml:"workers"`
	}

	if yaml.Unmarshal(raw, &stand) != nil || stand.Cluster == "" || len(stand.ControlPlanes) == 0 {
		return
	}

	dir := filepath.Dir(path)
	af.Talosconfig = filepath.Join(dir, "creds", "admin.talosconfig")
	af.Kubeconfig = filepath.Join(dir, "creds", "admin.kubeconfig")
	af.QEMU = &struct {
		State string `yaml:"state"`
		Name  string `yaml:"name"`
	}{State: filepath.Join(dir, "clusters"), Name: stand.Cluster}

	for _, ip := range stand.ControlPlanes {
		af.Nodes = append(af.Nodes, &Node{IP: ip, Role: "controlplane"})
	}

	for _, ip := range stand.Workers {
		af.Nodes = append(af.Nodes, &Node{IP: ip, Role: "worker"})
	}
}

// assignAliases names the nodes without an alias cp-N and worker-N, in order.
func assignAliases(nodes []*Node) error {
	counts := map[string]int{}

	for _, n := range nodes {
		if n.Role != "controlplane" && n.Role != "worker" {
			return fmt.Errorf("node %s: role must be controlplane or worker, not %q", n.IP, n.Role)
		}

		if n.Alias == "" {
			prefix := map[string]string{"controlplane": "cp", "worker": "worker"}[n.Role]
			counts[prefix]++
			n.Alias = fmt.Sprintf("%s-%d", prefix, counts[prefix])
		}
	}

	return nil
}

// Attach connects to a cluster described by an attach file.
func Attach(ctx context.Context, path string) (*Cluster, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the attach file: %w", err)
	}

	var af AttachFile
	if err := yaml.Unmarshal(raw, &af); err != nil {
		return nil, fmt.Errorf("cannot parse the attach file %s: %w", path, err)
	}

	readStandFile(path, raw, &af)

	c := &Cluster{Talosconfig: af.Talosconfig, Kubeconfig: af.Kubeconfig, Nodes: af.Nodes}

	if err := assignAliases(c.Nodes); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	if af.QEMU != nil {
		c.Name, c.StateDir = af.QEMU.Name, af.QEMU.State

		if err := c.loadQEMUState(ctx); err != nil {
			return nil, err
		}
	}

	if len(c.Nodes) == 0 {
		return nil, fmt.Errorf("the attach file %s lists no nodes and names no QEMU state to read them from", path)
	}

	if c.Talosconfig == "" || c.Kubeconfig == "" {
		return nil, fmt.Errorf("the attach file %s must name both talosconfig and kubeconfig", path)
	}

	if c.Name == "" {
		c.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}

	if err := c.connectKubernetes(); err != nil {
		return nil, err
	}

	return c, nil
}

// CreateOptions are the inputs of an owned cluster.
type CreateOptions struct {
	Talosctl     string
	StateDir     string
	Name         string
	CIDR         string
	WorkDir      string
	InstallImage string
	// Artifacts holds vmlinuz-amd64 and initramfs-amd64.xz of the version.
	Artifacts    string
	CNIBundle    string
	Registry     string
	Topology     Topology
	Setup        Setup
	CPUs         string
	MemoryCP     int
	MemoryWorker int
	DiskMiB      int
}

// Create boots a new QEMU cluster with talosctl cluster create.
func Create(ctx context.Context, rec *Recorder, o CreateOptions) (*Cluster, error) {
	c := &Cluster{
		Name: o.Name, StateDir: o.StateDir, Owned: true,
		Talosconfig: filepath.Join(o.WorkDir, "talosconfig"),
		Kubeconfig:  filepath.Join(o.WorkDir, "kubeconfig"),
	}

	// A cluster left by an interrupted run holds the network and the disks.
	_, _ = Quiet(ctx, 5*time.Minute, o.Talosctl, "cluster", "destroy", "--provisioner", "qemu", "--name", o.Name, "--state", o.StateDir) //nolint:errcheck

	args := []string{
		"cluster", "create",
		"--provisioner", "qemu",
		"--name", o.Name,
		"--state", o.StateDir,
		"--cidr", o.CIDR,
		"--controlplanes", strconv.Itoa(o.Topology.ControlPlanes),
		"--workers", strconv.Itoa(o.Topology.Workers),
		"--cpus", o.CPUs,
		"--cpus-workers", o.CPUs,
		"--memory", strconv.Itoa(o.MemoryCP),
		"--memory-workers", strconv.Itoa(o.MemoryWorker),
		"--disk", strconv.Itoa(o.DiskMiB),
		// Six preallocated disks fill most of the runner's disk before a
		// node boots; sparse files grow only as the nodes write.
		"--disk-preallocate=false",
		"--install-image", o.InstallImage,
		"--vmlinuz-path", filepath.Join(o.Artifacts, "vmlinuz-amd64"),
		"--initrd-path", filepath.Join(o.Artifacts, "initramfs-amd64.xz"),
		"--cni-bundle-url", o.CNIBundle,
		// Our runners are VMs with nested KVM, where OVMF often stops before
		// it prints anything; SeaBIOS boots reliably.
		"--with-uefi=false",
		"--with-init-node=false",
		"--talosconfig", c.Talosconfig,
		"--skip-kubeconfig",
		"--wait-timeout", "30m",
		"--mtu", "1430",
	}

	var err error
	args, err = appendSetupPatches(args, o)
	if err != nil {
		return c, err
	}

	if _, err := rec.Run(ctx, 45*time.Minute, o.Talosctl, args...); err != nil {
		return c, fmt.Errorf("talosctl cluster create failed: %w", err)
	}

	if err := c.loadQEMUState(ctx); err != nil {
		return c, err
	}

	cp := c.ControlPlanes()[0]

	if _, err := rec.Run(ctx, 5*time.Minute, o.Talosctl, "--talosconfig", c.Talosconfig, "-e", cp.IP, "-n", cp.IP,
		"kubeconfig", c.Kubeconfig, "--force"); err != nil {
		return c, fmt.Errorf("cannot fetch the kubeconfig: %w", err)
	}

	if err := c.connectKubernetes(); err != nil {
		return c, err
	}

	return c, nil
}

// appendSetupPatches writes setup documents before starting any node.
func appendSetupPatches(args []string, o CreateOptions) ([]string, error) {
	if o.Topology.Workers == 0 {
		// allowSchedulingOnControlPlanes conflicts with the generated KubeNodeConfig,
		// so the taint goes away instead. Worker configurations are generated even
		// without workers and have no such taint.
		args = append(args, "--config-patch-control-plane", `apiVersion: v1alpha1
kind: KubeNodeConfig
taints:
  node-role.kubernetes.io/control-plane:
    $patch: delete
`)
	}

	patches := slices.Clone(o.Setup.Patches)

	if o.Setup.KubeSpan {
		endpoint := os.Getenv("HEIMDALL_SCENARIO_DISCOVERY_ENDPOINT")
		if endpoint == "" {
			return nil, errors.New("KubeSpan scenario requires HEIMDALL_SCENARIO_DISCOVERY_ENDPOINT pointing to a discovery service in the test network")
		}

		args = append(args, "--with-kubespan")
		patches = append(patches, fmt.Sprintf("apiVersion: v1alpha1\nkind: DiscoveryServiceConfig\nname: scenario\nendpoint: %q\n", endpoint))
	}

	if o.Registry != "" {
		patches = append(patches, fmt.Sprintf("machine:\n  registries:\n    mirrors:\n      %[1]s:\n        endpoints:\n          - http://%[1]s\n", o.Registry))
	}

	for i, groups := range [][]string{patches, o.Setup.ControlPlanePatches, o.Setup.WorkerPatches} {
		flag := []string{"--config-patch", "--config-patch-control-plane", "--config-patch-worker"}[i]

		for j, p := range groups {
			file := filepath.Join(o.WorkDir, fmt.Sprintf("patch-%d-%d.yaml", i, j))
			if err := os.WriteFile(file, []byte(p), 0o600); err != nil {
				return nil, fmt.Errorf("writing the config patch: %w", err)
			}

			args = append(args, flag, "@"+file)
		}
	}

	return args, nil
}

// Destroy saves the logs of an owned cluster and removes it.
func (c *Cluster) Destroy(ctx context.Context, rec *Recorder, talosctl, outDir string) error {
	c.closeClients()

	if !c.Owned {
		return nil
	}

	_, err := rec.Run(ctx, 15*time.Minute, talosctl, "cluster", "destroy",
		"--provisioner", "qemu", "--name", c.Name, "--state", c.StateDir,
		"--save-cluster-logs-archive-path", filepath.Join(outDir, "cluster-logs.tar.gz"),
		"--save-support-archive-path", filepath.Join(outDir, "support.zip"))

	return err
}

func (c *Cluster) closeClients() {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, cl := range c.clients {
		_ = cl.Close() //nolint:errcheck
	}

	c.clients = nil
}

// errNotQEMU marks faults that need a QEMU cluster on this host.
var errNotQEMU = errors.New("the fault needs a QEMU cluster on this host")
