// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/siderolabs/talos/internal/app/nodeapi"
)

// startTimeout is how long each part of the cluster may take to start.
const startTimeout = time.Minute

// cluster is a control plane without kubelet, scheduler and controllers: nothing runs in it, but
// kube-apiserver authorizes requests and passes them on to nodeapi as in a real cluster.
type cluster struct {
	pki    *pki
	client kubernetes.Interface
	// url is the address of kube-apiserver, and etcd the address of etcd
	url, etcd string
	// adminKubeconfig is what nodeapi reaches kube-apiserver with
	adminKubeconfig string
}

// startCluster starts etcd and kube-apiserver, which stop with ctx.
func startCluster(ctx context.Context, group *errgroup.Group, dir, assets string, p *pki) (*cluster, error) {
	if assets == "" {
		var err error

		if assets, err = assetsDir(ctx); err != nil {
			return nil, err
		}
	}

	if err := p.writeFiles(dir); err != nil {
		return nil, err
	}

	ports, err := freePorts(ctx, 3)
	if err != nil {
		return nil, err
	}

	c := &cluster{
		pki:  p,
		etcd: "https://127.0.0.1:" + ports[0],
		url:  "https://127.0.0.1:" + ports[2],
	}

	file := func(name string) string { return filepath.Join(dir, name) }

	startProgram(ctx, group, dir, filepath.Join(assets, "etcd"),
		"--name="+controlPlaneName,
		"--data-dir="+file("etcd"),
		"--unsafe-no-fsync",
		"--listen-client-urls="+c.etcd,
		"--advertise-client-urls="+c.etcd,
		"--listen-peer-urls=http://127.0.0.1:"+ports[1],
		"--initial-advertise-peer-urls=http://127.0.0.1:"+ports[1],
		"--initial-cluster="+controlPlaneName+"=http://127.0.0.1:"+ports[1],
		"--client-cert-auth",
		"--trusted-ca-file="+file("etcd-ca.crt"),
		"--cert-file="+file("etcd.crt"),
		"--key-file="+file("etcd.key"),
	)

	startProgram(ctx, group, dir, filepath.Join(assets, "kube-apiserver"),
		"--bind-address=127.0.0.1",
		"--advertise-address=127.0.0.1",
		"--endpoint-reconciler-type=none",
		"--secure-port="+ports[2],
		"--cert-dir="+dir,
		"--service-cluster-ip-range=10.96.0.0/12",
		"--authorization-mode=RBAC",
		// without controllers there are no service accounts
		"--disable-admission-plugins=ServiceAccount",
		"--etcd-servers="+c.etcd,
		"--etcd-cafile="+file("etcd-ca.crt"),
		"--etcd-certfile="+file("etcd.crt"),
		"--etcd-keyfile="+file("etcd.key"),
		"--client-ca-file="+file("kubernetes-ca.crt"),
		"--tls-cert-file="+file("kubernetes.crt"),
		"--tls-private-key-file="+file("kubernetes.key"),
		"--service-account-issuer="+c.url,
		"--service-account-key-file="+file("service-account.key"),
		"--service-account-signing-key-file="+file("service-account.key"),
		// these are the flags of a HeimdallOS control plane, which nodeapi relies on
		"--requestheader-client-ca-file="+file("aggregator-ca.crt"),
		"--requestheader-allowed-names="+nodeapi.FrontProxyClientName,
		"--requestheader-extra-headers-prefix=X-Remote-Extra-",
		"--requestheader-group-headers=X-Remote-Group",
		"--requestheader-username-headers=X-Remote-User",
		"--proxy-client-cert-file="+file("aggregator.crt"),
		"--proxy-client-key-file="+file("aggregator.key"),
	)

	if err := c.prepare(ctx); err != nil {
		return nil, err
	}

	return c, nil
}

// writeFiles writes the certificates that etcd and kube-apiserver read.
func (p *pki) writeFiles(dir string) error {
	files := map[string][]byte{"service-account.key": p.serviceAccount}

	for name, a := range map[string]*authority{"etcd": p.etcd, "kubernetes": p.kubernetes, "aggregator": p.aggregator} {
		commonName := name

		if a == p.aggregator {
			commonName = nodeapi.FrontProxyClientName
		}

		cert, err := a.issue(commonName)
		if err != nil {
			return err
		}

		files[name+"-ca.crt"] = a.ca.CrtPEM
		files[name+".crt"] = cert.Crt
		files[name+".key"] = cert.Key
	}

	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			return fmt.Errorf("writing the keys: %w", err)
		}
	}

	return nil
}

// freePorts returns free TCP ports on 127.0.0.1.
func freePorts(ctx context.Context, n int) ([]string, error) {
	ports := make([]string, 0, n)
	listeners := make([]net.Listener, 0, n)

	// they stay open until all ports are found, so that the ports differ
	defer func() {
		for _, listener := range listeners {
			listener.Close() //nolint:errcheck
		}
	}()

	for range n {
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("finding a free port: %w", err)
		}

		listeners = append(listeners, listener)
		ports = append(ports, strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)) //nolint:forcetypeassert
	}

	return ports, nil
}

// startProgram runs a program until ctx ends. If the program ends earlier, everything ends, and the
// error shows the last lines of its log.
func startProgram(ctx context.Context, group *errgroup.Group, dir, path string, args ...string) {
	name := filepath.Base(path)

	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second

	group.Go(func() error {
		output := &tail{}
		cmd.Stdout, cmd.Stderr = output, output

		err := cmd.Run()
		if ctx.Err() != nil {
			return nil
		}

		return fmt.Errorf("%s ended: %w\n%s", name, err, output.String())
	})
}

// tail keeps the end of what is written to it.
type tail struct {
	content []byte
}

const tailSize = 4096

// Write implements io.Writer.
func (t *tail) Write(p []byte) (int, error) {
	t.content = append(t.content, p...)
	t.content = t.content[max(0, len(t.content)-tailSize):]

	return len(p), nil
}

// String returns the end.
func (t *tail) String() string { return string(t.content) }

// prepare waits for kube-apiserver and creates the nodes and the permissions of the users.
func (c *cluster) prepare(ctx context.Context) error {
	config, err := c.pki.kubeconfig(c.url)
	if err != nil {
		return err
	}

	raw, err := clientcmd.Write(*config)
	if err != nil {
		return fmt.Errorf("encoding the kubeconfig: %w", err)
	}

	c.adminKubeconfig = string(raw)

	rest, err := clientcmd.RESTConfigFromKubeConfig(raw)
	if err != nil {
		return fmt.Errorf("reading the kubeconfig: %w", err)
	}

	if c.client, err = kubernetes.NewForConfig(rest); err != nil {
		return fmt.Errorf("creating the Kubernetes client: %w", err)
	}

	if err := c.waitFor(ctx, "/readyz"); err != nil {
		return err
	}

	for name, address := range map[string]string{controlPlaneName: controlPlaneIP, workerName: workerIP} {
		if _, err = c.client.CoreV1().Nodes().Create(ctx, &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: address}}},
		}, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("creating node %s: %w", name, err)
		}
	}

	// admin is a cluster administrator already
	for user, clusterRole := range map[string]string{"operator": nodeapi.ClusterRoleOperator, "reader": nodeapi.ClusterRoleReader} {
		if _, err = c.client.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: clusterRole},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: clusterRole},
			Subjects:   []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: user}},
		}, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("giving %s its permissions: %w", user, err)
		}
	}

	return nil
}

// waitForNodeAPI waits until kube-apiserver serves the API group of nodeapi.
func (c *cluster) waitForNodeAPI(ctx context.Context) error {
	return c.waitFor(ctx, "/apis/"+nodeapi.GroupVersion)
}

// waitFor waits until kube-apiserver answers a request for path.
func (c *cluster) waitFor(ctx context.Context, path string) error {
	var last error

	err := wait.PollUntilContextTimeout(ctx, 200*time.Millisecond, startTimeout, true, func(ctx context.Context) (bool, error) {
		_, last = c.client.Discovery().RESTClient().Get().AbsPath(path).DoRaw(ctx)

		return last == nil, nil
	})
	if err != nil {
		return fmt.Errorf("waiting for %s of kube-apiserver: %w: %w", path, err, last)
	}

	return nil
}
