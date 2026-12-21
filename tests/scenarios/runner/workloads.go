// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"strings"
	"text/template"
	"time"
)

//go:embed manifests/*.tmpl
var manifestFS embed.FS

var manifests = template.Must(template.ParseFS(manifestFS, "manifests/*.tmpl"))

// Images of the reference workloads. Both come from registry.k8s.io, which
// does not limit anonymous pulls the way Docker Hub does.
const (
	busyboxImage = "registry.k8s.io/e2e-test-images/busybox:1.36.1-1"
	agnhostImage = "registry.k8s.io/e2e-test-images/agnhost:2.53"
)

var workloadNames = []string{"counter", "web", "echo", "etcd-writer"}

// manifestData is what the manifest templates are filled with.
type manifestData struct {
	Namespace, RunID, Node, Name, Fault, Script string
	Busybox, Agnhost                            string
	CounterPort, WebPort, EchoPort              int
}

func (r *Run) manifestData() manifestData {
	return manifestData{
		Namespace: r.namespace, RunID: r.id,
		Busybox: busyboxImage, Agnhost: agnhostImage,
		CounterPort: r.ports.counter, WebPort: r.ports.web, EchoPort: r.ports.echo,
	}
}

func render(name string, data manifestData) (string, error) {
	var buf bytes.Buffer
	if err := manifests.ExecuteTemplate(&buf, name, data); err != nil {
		return "", fmt.Errorf("cannot render %s: %w", name, err)
	}

	return buf.String(), nil
}

// kubectlApply shows and runs kubectl apply with a manifest on standard input.
func (r *Run) kubectlApply(ctx context.Context, manifest string) error {
	file, err := r.writeWork(fmt.Sprintf("manifest-%d.yaml", time.Now().UnixNano()), manifest)
	if err != nil {
		return err
	}

	_, err = r.rec.Run(ctx, 2*time.Minute, "kubectl", "apply", "-f", file)

	return err
}

// deployWorkloads starts the reference workloads of the scenario and waits
// until they serve.
func (r *Run) deployWorkloads(ctx context.Context) error {
	ns, err := render("namespace.yaml.tmpl", r.manifestData())
	if err != nil {
		return err
	}

	if err := r.kubectlApply(ctx, ns); err != nil {
		return fmt.Errorf("cannot create the namespace %s: %w", r.namespace, err)
	}

	for _, w := range r.sc.Setup.Workloads {
		if err := r.deployWorkload(ctx, w); err != nil {
			return err
		}
	}

	for _, w := range r.sc.Setup.Workloads {
		if w.Name == "etcd-writer" {
			continue
		}

		if _, err := r.rec.Run(ctx, 6*time.Minute, "kubectl", "-n", r.namespace, "rollout", "status",
			"deployment/"+w.Name, "--timeout=5m"); err != nil {
			return fmt.Errorf("the %s workload did not become ready: %w", w.Name, err)
		}
	}

	return nil
}

// deployWorkload applies the manifest of one workload. The etcd writer is
// not a manifest: it runs in the runner and writes through the API.
func (r *Run) deployWorkload(ctx context.Context, w Workload) error {
	data := r.manifestData()

	if w.Node != "" {
		n, err := r.cl.Node(w.Node)
		if err != nil {
			return fmt.Errorf("workload %s: %w", w.Name, err)
		}

		data.Node = n.Name
	}

	switch w.Name {
	case "counter":
		if data.Node == "" {
			data.Node = r.defaultWorkloadNode().Name
		}

		r.counterNode = data.Node
	case "echo":
		if data.Node == "" {
			return errors.New("the echo workload needs a node")
		}
	case "etcd-writer":
		r.writer = newWriter(r)

		return nil
	}

	manifest, err := render(w.Name+".yaml.tmpl", data)
	if err != nil {
		return err
	}

	if err := r.kubectlApply(ctx, manifest); err != nil {
		return fmt.Errorf("cannot deploy the %s workload: %w", w.Name, err)
	}

	return nil
}

// waitServing waits until every node answers on the NodePort of every
// probed workload. A rollout is complete before the service rules reach all
// nodes, and the probes must not count that delay against the product.
func (r *Run) waitServing(ctx context.Context) error {
	checks := map[string]struct {
		port  int
		path  string
		nodes []*Node
	}{
		"web":     {r.ports.web, "/hostname", r.cl.Nodes},
		"counter": {r.ports.counter, "/counter", r.cl.Nodes},
		"echo":    {r.ports.echo, "/hostname", r.cl.ControlPlanes()},
	}

	for name, c := range checks {
		if !r.hasWorkload(name) {
			continue
		}

		for _, n := range c.nodes {
			url := fmt.Sprintf("http://%s%s", hostPort(n.IP, c.port), c.path)

			if err := poll(ctx, 3*time.Minute, 2*time.Second, func() error {
				_, err := httpGet(ctx, url)

				return err
			}); err != nil {
				return fmt.Errorf("the %s workload does not answer through %s: %w", name, n.Alias, err)
			}
		}
	}

	return nil
}

func (r *Run) defaultWorkloadNode() *Node {
	if ws := r.cl.Workers(); len(ws) > 0 {
		return ws[0]
	}

	return r.cl.Nodes[0]
}

func (r *Run) hasWorkload(name string) bool {
	for _, w := range r.sc.Setup.Workloads {
		if w.Name == name {
			return true
		}
	}

	return false
}

// removeWorkloads deletes what the run created on a cluster it does not own.
func (r *Run) removeWorkloads(ctx context.Context) {
	_, _ = r.rec.Run(ctx, 5*time.Minute, "kubectl", "delete", "namespace", r.namespace, "--wait=false")        //nolint:errcheck
	_, _ = r.rec.Run(ctx, 2*time.Minute, "kubectl", "delete", "pv", "-l", "heimdallos.dev/scenario-run="+r.id) //nolint:errcheck
}

// nodePod runs a privileged pod with a shell script on a node and waits for
// it to finish. It returns the output of the script.
func (r *Run) nodePod(ctx context.Context, n *Node, fault, script string, timeout time.Duration) (string, error) {
	data := r.manifestData()
	data.Node = n.Name
	data.Fault = fault
	data.Script = script
	data.Name = fmt.Sprintf("fault-%s-%d", strings.ReplaceAll(fault, ".", "-"), time.Now().UnixNano()%1_000_000)

	manifest, err := render("node-pod.yaml.tmpl", data)
	if err != nil {
		return "", err
	}

	if err := r.kubectlApply(ctx, manifest); err != nil {
		return "", err
	}

	pod := "pod/" + data.Name

	defer func() {
		_, _ = Quiet(context.Background(), time.Minute, "kubectl", "-n", r.namespace, "delete", pod, "--wait=false") //nolint:errcheck
	}()

	deadline := time.Now().Add(timeout)

	for {
		phase, _ := Quiet(ctx, 20*time.Second, "kubectl", "-n", r.namespace, "get", pod, "-o", "jsonpath={.status.phase}") //nolint:errcheck

		switch strings.TrimSpace(phase) {
		case "Succeeded":
			return r.rec.Run(ctx, time.Minute, "kubectl", "-n", r.namespace, "logs", pod)
		case "Failed":
			out, _ := r.rec.Run(ctx, time.Minute, "kubectl", "-n", r.namespace, "logs", pod) //nolint:errcheck

			return out, fmt.Errorf("the fault pod on %s failed", n.Alias)
		}

		if time.Now().After(deadline) {
			_, _ = r.rec.Run(ctx, time.Minute, "kubectl", "-n", r.namespace, "describe", pod) //nolint:errcheck

			return "", fmt.Errorf("the fault pod on %s did not finish within %s", n.Alias, timeout)
		}

		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}
