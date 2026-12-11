// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/kubespan"
)

// StepResult is the outcome of one step.
type StepResult struct {
	Name     string    `json:"name"`
	Started  time.Time `json:"started"`
	Seconds  float64   `json:"seconds"`
	Passed   bool      `json:"passed"`
	Error    string    `json:"error,omitempty"`
	Recorded string    `json:"recording_offset,omitempty"`
}

func (r *Run) runStep(ctx context.Context, st Step) error {
	timeout := st.Timeout.Duration
	if timeout == 0 {
		timeout = 15 * time.Minute
	}

	switch st.Do {
	case "wait":
		r.rec.Say("Waiting %s", st.Duration)

		return sleep(ctx, st.Duration.Duration)
	case "talosctl", "kubectl":
		return r.command(ctx, st, timeout)
	case "inject":
		return r.inject(ctx, st.Fault)
	case "revert":
		return r.revert(ctx, st.Fault)
	case "wait-healthy":
		return r.waitHealthy(ctx, timeout)
	case "upgrade":
		return r.upgrade(ctx, st, timeout)
	case "rollback":
		return r.rollback(ctx, st, timeout)
	case "reboot":
		return r.reboot(ctx, st, timeout)
	case "expect-version":
		return r.forNodes(ctx, st, func(n *Node) error { return r.expectVersion(ctx, n, st.Version, timeout) })
	case "etcd-snapshot":
		return r.etcdSnapshot(ctx, st, timeout)
	case "expect-api":
		return r.expectAPI(ctx, st.State, timeout)
	case "expect-etcd":
		return r.expectEtcd(ctx, st.Count, timeout)
	case "expect-node":
		return r.forNodes(ctx, st, func(n *Node) error { return r.expectNode(ctx, n, st.State, timeout) })
	case "expect-service":
		return r.forNodes(ctx, st, func(n *Node) error { return r.expectService(ctx, n, st.Service, st.State, timeout) })
	case "wipe-disk":
		if !r.cl.QEMU {
			return fmt.Errorf("wipe-disk: %w", errNotQEMU)
		}

		return r.forNodes(ctx, st, func(n *Node) error {
			r.touch(n.Alias, "reboot")
			r.touch(n.Alias, "reboot")

			return r.wipeDisk(n)
		})
	case "power-on":
		return r.forNodes(ctx, st, func(n *Node) error { return r.cl.power(ctx, n, "poweron") })
	case "outage-begin", "outage-end":
		r.outage(st.Do == "outage-begin", st.Probes)

		return nil
	case "expect-kubespan-peers":
		return r.forNodes(ctx, st, func(n *Node) error { return r.expectKubeSpanPeers(ctx, n, st.Count, timeout) })
	case "expect-fault-hits":
		return r.expectFaultHits(ctx, st)
	case "expect-workload":
		return r.expectWorkload(ctx, st.Workload, timeout)
	}

	return fmt.Errorf("action %q is not implemented", st.Do)
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// poll calls f until it returns nil or the timeout passes.
func poll(ctx context.Context, timeout, every time.Duration, f func() error) error {
	deadline := time.Now().Add(timeout)

	for {
		err := f()
		if err == nil {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("still not done after %s: %w", timeout, err)
		}

		if err := sleep(ctx, every); err != nil {
			return err
		}
	}
}

func (r *Run) forNodes(ctx context.Context, st Step, f func(*Node) error) error {
	nodes, err := r.resolveNodes(ctx, st.Nodes)
	if err != nil {
		return err
	}

	for _, n := range nodes {
		if err := f(n); err != nil {
			return err
		}
	}

	return nil
}

// resolveNodes turns node references into nodes. A reference is an alias
// such as cp-1, a host name, an address, or one of controlplanes, workers,
// all, etcd-leader and etcd-followers, which are resolved when the step runs.
func (r *Run) resolveNodes(ctx context.Context, refs []string) ([]*Node, error) {
	var out []*Node

	add := func(ns ...*Node) {
		for _, n := range ns {
			if !containsNode(out, n) {
				out = append(out, n)
			}
		}
	}

	for _, ref := range refs {
		switch ref {
		case "all":
			add(r.cl.Nodes...)
		case "controlplanes":
			add(r.cl.ControlPlanes()...)
		case "workers":
			add(r.cl.Workers()...)
		case "etcd-leader", "etcd-followers":
			leader, err := r.etcdLeader(ctx)
			if err != nil {
				return nil, err
			}

			if ref == "etcd-leader" {
				add(leader)
			} else {
				for _, n := range r.cl.ControlPlanes() {
					if n != leader {
						add(n)
					}
				}
			}
		default:
			n, err := r.cl.Node(ref)
			if err != nil {
				return nil, err
			}

			add(n)
		}
	}

	if len(out) == 0 {
		return nil, errors.New("the step names no nodes")
	}

	return out, nil
}

// etcdLeader asks the control plane nodes which member leads etcd.
func (r *Run) etcdLeader(ctx context.Context) (*Node, error) {
	var lastErr error

	for range 30 {
		ids := map[uint64]*Node{}

		var leader uint64

		for _, n := range r.cl.ControlPlanes() {
			sctx, cancel := context.WithTimeout(ctx, 5*time.Second)

			c, err := r.cl.Talos(sctx, n)
			if err == nil {
				var resp *machine.EtcdStatusResponse

				resp, err = c.EtcdStatus(sctx)
				if err == nil && len(resp.GetMessages()) > 0 {
					ms := resp.GetMessages()[0].GetMemberStatus()
					ids[ms.GetMemberId()] = n

					if ms.GetLeader() != 0 {
						leader = ms.GetLeader()
					}
				}
			}

			cancel()

			if err != nil {
				lastErr = err
			}
		}

		if n, ok := ids[leader]; ok && leader != 0 {
			r.rec.Note("etcd leader: %s (%s)", n.Alias, n.IP)

			return n, nil
		}

		if err := sleep(ctx, 5*time.Second); err != nil {
			return nil, err
		}
	}

	return nil, fmt.Errorf("cannot find the etcd leader: %v", lastErr)
}

// templateFuncs are available in the arguments of talosctl and kubectl steps.
func (r *Run) expand(st Step, arg string) (string, error) {
	if !strings.Contains(arg, "{{") {
		return arg, nil
	}

	var patchFile string

	funcs := template.FuncMap{
		"ip": func(ref string) (string, error) {
			n, err := r.cl.Node(ref)
			if err != nil {
				return "", err
			}

			return n.IP, nil
		},
		"name": func(ref string) (string, error) {
			n, err := r.cl.Node(ref)
			if err != nil {
				return "", err
			}

			return n.Name, nil
		},
		"image": func(v string) (string, error) { return r.image(v) },
		"out":   func(f string) string { return r.outPath(f) },
		"patch": func() (string, error) {
			if patchFile != "" {
				return patchFile, nil
			}

			if st.Patch == "" {
				return "", errors.New("the step uses {{patch}} but has no patch")
			}

			var err error

			patchFile, err = r.writeWork(fmt.Sprintf("step-patch-%d.yaml", time.Now().UnixNano()), st.Patch)

			return patchFile, err
		},
		"namespace": func() string { return r.namespace },
	}

	t, err := template.New("arg").Funcs(funcs).Parse(arg)
	if err != nil {
		return "", fmt.Errorf("argument %q: %w", arg, err)
	}

	var buf bytes.Buffer
	if err := t.Execute(&buf, nil); err != nil {
		return "", fmt.Errorf("argument %q: %w", arg, err)
	}

	return buf.String(), nil
}

var rebootingCommands = []string{"reboot", "reset", "upgrade", "rollback", "shutdown"}

// command runs a talosctl or kubectl step and checks its result and output.
func (r *Run) command(ctx context.Context, st Step, timeout time.Duration) error {
	args := make([]string, 0, len(st.Args)+4)

	for _, a := range st.Args {
		e, err := r.expand(st, a)
		if err != nil {
			return err
		}

		args = append(args, e)
	}

	bin := "kubectl"

	if st.Do == "talosctl" {
		bin = r.opts.Talosctl

		if len(st.Nodes) > 0 {
			nodes, err := r.resolveNodes(ctx, st.Nodes)
			if err != nil {
				return err
			}

			args = append([]string{"-e", nodes[0].IP, "-n", strings.Join(IPs(nodes), ",")}, args...)

			for _, n := range nodes {
				r.touch(n.Alias, "config")

				if len(st.Args) > 0 && slices.Contains(rebootingCommands, st.Args[0]) {
					r.touch(n.Alias, "reboot")
				}
			}
		}
	}

	run := r.rec.Run
	if st.HideOutput {
		run = r.rec.RunHidden
	}

	out, err := run(ctx, timeout, bin, args...)

	switch {
	case st.Expect == "failure" && err == nil:
		return errors.New("the command succeeded, but the scenario expects it to fail")
	case st.Expect != "failure" && err != nil:
		return fmt.Errorf("the command failed: %w", err)
	}

	for _, s := range st.OutputContains {
		if !strings.Contains(out, s) {
			return fmt.Errorf("the output does not contain %q", s)
		}
	}

	for _, s := range st.OutputNotContains {
		if strings.Contains(out, s) {
			return fmt.Errorf("the output contains %q, which the scenario does not expect", s)
		}
	}

	if st.Do == "talosctl" && slices.Contains(args, "--recover-from") || slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--recover-from=") }) {
		r.mu.Lock()
		r.restoredAt = time.Now()
		r.mu.Unlock()
	}

	return nil
}

// firstReachable returns the first of the nodes that answers on the node API.
func (r *Run) firstReachable(ctx context.Context, nodes []*Node) (*Node, error) {
	var lastErr error

	for _, n := range nodes {
		vctx, cancel := context.WithTimeout(ctx, 5*time.Second)

		c, err := r.cl.Talos(vctx, n)
		if err == nil {
			_, err = c.Version(vctx)
		}

		cancel()

		if err == nil {
			return n, nil
		}

		lastErr = err
	}

	return nil, fmt.Errorf("no node answers on the node API: %w", lastErr)
}

func (r *Run) waitHealthy(ctx context.Context, timeout time.Duration) error {
	r.rec.Say("Waiting until the whole cluster is healthy")

	var cp *Node

	if err := poll(ctx, timeout, 10*time.Second, func() (err error) {
		cp, err = r.firstReachable(ctx, r.cl.ControlPlanes())

		return err
	}); err != nil {
		return err
	}

	args := []string{"-e", cp.IP, "-n", cp.IP, "health",
		"--control-plane-nodes", strings.Join(IPs(r.cl.ControlPlanes()), ","),
		"--wait-timeout", timeout.String(),
	}

	if ws := r.cl.Workers(); len(ws) > 0 {
		args = append(args, "--worker-nodes", strings.Join(IPs(ws), ","))
	}

	if _, err := r.rec.Run(ctx, timeout+time.Minute, r.opts.Talosctl, args...); err != nil {
		return fmt.Errorf("talosctl health: %w", err)
	}

	if _, err := r.rec.Run(ctx, timeout, "kubectl", "wait", "--for=condition=Ready", "nodes", "--all", "--timeout="+timeout.String()); err != nil {
		return err
	}

	for _, w := range r.sc.Setup.Workloads {
		if w.Name == "etcd-writer" {
			continue
		}

		if _, err := r.rec.Run(ctx, timeout, "kubectl", "-n", r.namespace, "rollout", "status", "deployment/"+w.Name, "--timeout="+timeout.String()); err != nil {
			return err
		}
	}

	return nil
}

func (r *Run) upgrade(ctx context.Context, st Step, timeout time.Duration) error {
	image, err := r.image(st.Version)
	if err != nil {
		return err
	}

	return r.forNodes(ctx, st, func(n *Node) error {
		r.touch(n.Alias, "reboot")
		r.rec.Say("Upgrading %s to %s", n.Alias, image)

		if _, err := r.rec.Run(ctx, timeout+time.Minute, r.opts.Talosctl, "-e", n.IP, "-n", n.IP, "upgrade",
			"--image", image, "--wait", "--timeout", timeout.String()); err != nil {
			return fmt.Errorf("upgrade of %s: %w", n.Alias, err)
		}

		if err := r.expectVersion(ctx, n, st.Version, 10*time.Minute); err != nil {
			return err
		}

		return r.expectNode(ctx, n, "ready", 10*time.Minute)
	})
}

func (r *Run) bootID(ctx context.Context, n *Node) (string, error) {
	bctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	c, err := r.cl.Talos(bctx, n)
	if err != nil {
		return "", err
	}

	rc, err := c.Read(bctx, "/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}

	defer rc.Close() //nolint:errcheck

	raw, err := io.ReadAll(rc)

	return strings.TrimSpace(string(raw)), err
}

func (r *Run) rollback(ctx context.Context, st Step, timeout time.Duration) error {
	return r.forNodes(ctx, st, func(n *Node) error {
		r.touch(n.Alias, "reboot")

		before, err := r.bootID(ctx, n)
		if err != nil {
			return fmt.Errorf("cannot read the boot ID of %s: %w", n.Alias, err)
		}

		if _, err := r.rec.Run(ctx, 2*time.Minute, r.opts.Talosctl, "-e", n.IP, "-n", n.IP, "rollback"); err != nil {
			return fmt.Errorf("rollback of %s: %w", n.Alias, err)
		}

		r.rec.Say("Waiting for %s to boot the previous version", n.Alias)

		if err := poll(ctx, timeout, 5*time.Second, func() error {
			id, err := r.bootID(ctx, n)
			if err != nil {
				return err
			}

			if id == before {
				return fmt.Errorf("%s has not rebooted yet", n.Alias)
			}

			return nil
		}); err != nil {
			return err
		}

		if err := r.expectVersion(ctx, n, st.Version, 10*time.Minute); err != nil {
			return err
		}

		return r.expectNode(ctx, n, "ready", 10*time.Minute)
	})
}

func (r *Run) reboot(ctx context.Context, st Step, timeout time.Duration) error {
	return r.forNodes(ctx, st, func(n *Node) error {
		r.touch(n.Alias, "reboot")
		r.rec.Say("Rebooting %s", n.Alias)

		args := []string{"-e", n.IP, "-n", n.IP, "reboot", "--wait", "--timeout", timeout.String()}
		args = append(args, st.Args...)

		if _, err := r.rec.Run(ctx, timeout+time.Minute, r.opts.Talosctl, args...); err != nil {
			return fmt.Errorf("reboot of %s: %w", n.Alias, err)
		}

		return r.expectNode(ctx, n, "ready", 10*time.Minute)
	})
}

func (r *Run) expectVersion(ctx context.Context, n *Node, version string, timeout time.Duration) error {
	want, err := r.resolveVersion(version)
	if err != nil {
		return err
	}

	var got string

	err = poll(ctx, timeout, 5*time.Second, func() error {
		vctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		c, err := r.cl.Talos(vctx, n)
		if err != nil {
			return err
		}

		resp, err := c.Version(vctx)
		if err != nil {
			return err
		}

		if len(resp.GetMessages()) == 0 {
			return errors.New("empty version response")
		}

		got = resp.GetMessages()[0].GetVersion().GetTag()
		if got != want {
			return fmt.Errorf("%s runs %s, not %s", n.Alias, got, want)
		}

		return nil
	})
	if err != nil {
		return err
	}

	r.rec.Note("%s runs %s", n.Alias, got)

	return nil
}

func (r *Run) etcdSnapshot(ctx context.Context, st Step, timeout time.Duration) error {
	nodes, err := r.resolveNodes(ctx, st.Nodes)
	if err != nil {
		return err
	}

	file := st.File
	if file == "" {
		file = "etcd.snapshot"
	}

	mark := 0
	if r.writer != nil {
		mark = r.writer.mark("snapshot")
	}

	if _, err := r.rec.Run(ctx, timeout, r.opts.Talosctl, "-e", nodes[0].IP, "-n", nodes[0].IP, "etcd", "snapshot", r.outPath(file)); err != nil {
		return err
	}

	if r.writer != nil {
		r.rec.Note("the snapshot holds at least the first %d writes of the etcd-writer", mark)
	}

	return nil
}

func (r *Run) expectAPI(ctx context.Context, state string, timeout time.Duration) error {
	want := state != "down"
	r.rec.Say("Expecting the Kubernetes API to be %s", map[bool]string{true: "up", false: "down"}[want])

	start := time.Now()

	err := poll(ctx, timeout, 3*time.Second, func() error {
		err := r.apiReady(ctx, 0)
		if (err == nil) != want {
			if want {
				return fmt.Errorf("the API is not ready: %w", err)
			}

			return errors.New("the API still answers")
		}

		return nil
	})
	if err == nil {
		r.rec.Note("after %s", time.Since(start).Round(time.Second))
	}

	return err
}

func (r *Run) expectEtcd(ctx context.Context, count int, timeout time.Duration) error {
	r.rec.Say("Expecting %d healthy etcd members", count)

	var summary string

	err := poll(ctx, timeout, 5*time.Second, func() error {
		healthy := 0
		leaders := map[uint64]bool{}

		var problems []string

		for _, n := range r.cl.ControlPlanes() {
			sctx, cancel := context.WithTimeout(ctx, 5*time.Second)

			c, err := r.cl.Talos(sctx, n)
			if err == nil {
				var resp *machine.EtcdStatusResponse

				resp, err = c.EtcdStatus(sctx)
				if err == nil && len(resp.GetMessages()) > 0 {
					ms := resp.GetMessages()[0].GetMemberStatus()
					if len(ms.GetErrors()) > 0 {
						err = fmt.Errorf("%s", strings.Join(ms.GetErrors(), "; "))
					} else if !ms.GetIsLearner() && ms.GetLeader() != 0 {
						healthy++
						leaders[ms.GetLeader()] = true
					}
				}
			}

			cancel()

			if err != nil {
				problems = append(problems, n.Alias+": "+err.Error())
			}
		}

		summary = fmt.Sprintf("%d healthy members, %d leaders", healthy, len(leaders))

		if healthy != count || len(leaders) != 1 {
			return fmt.Errorf("%s; %s", summary, strings.Join(problems, "; "))
		}

		return nil
	})
	if err == nil {
		r.rec.Note("etcd: %s", summary)
	}

	return err
}

func (r *Run) expectNode(ctx context.Context, n *Node, state string, timeout time.Duration) error {
	want := corev1.ConditionTrue
	if state == "not-ready" {
		want = corev1.ConditionFalse
	}

	err := poll(ctx, timeout, 5*time.Second, func() error {
		kctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		node, err := r.cl.kube.CoreV1().Nodes().Get(kctx, n.Name, metav1.GetOptions{})
		if err != nil {
			return err
		}

		for _, c := range node.Status.Conditions {
			if c.Type == corev1.NodeReady {
				ready := c.Status
				if ready == corev1.ConditionUnknown {
					ready = corev1.ConditionFalse
				}

				if ready == want {
					return nil
				}

				return fmt.Errorf("node %s is Ready=%s (%s)", n.Alias, c.Status, c.Message)
			}
		}

		return fmt.Errorf("node %s reports no Ready condition", n.Alias)
	})
	if err == nil {
		r.rec.Note("node %s is %s", n.Alias, map[corev1.ConditionStatus]string{corev1.ConditionTrue: "Ready", corev1.ConditionFalse: "not Ready"}[want])
	}

	return err
}

func (r *Run) expectService(ctx context.Context, n *Node, service, state string, timeout time.Duration) error {
	var got string

	err := poll(ctx, timeout, 5*time.Second, func() error {
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		c, err := r.cl.Talos(sctx, n)
		if err != nil {
			return err
		}

		infos, err := c.ServiceInfo(sctx, service)
		if err != nil {
			return err
		}

		if len(infos) == 0 || infos[0].Service == nil {
			return fmt.Errorf("%s has no service %s", n.Alias, service)
		}

		got = infos[0].Service.GetState()
		if !strings.EqualFold(got, state) {
			return fmt.Errorf("service %s on %s is %s, not %s", service, n.Alias, got, state)
		}

		return nil
	})
	if err == nil {
		r.rec.Note("service %s on %s is %s", service, n.Alias, got)
	}

	return err
}

func (r *Run) expectKubeSpanPeers(ctx context.Context, n *Node, count int, timeout time.Duration) error {
	var summary string

	err := poll(ctx, timeout, 5*time.Second, func() error {
		kctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()

		c, err := r.cl.Talos(kctx, n)
		if err != nil {
			return err
		}

		peers, err := safe.StateListAll[*kubespan.PeerStatus](kctx, c.COSI)
		if err != nil {
			return err
		}

		up := 0

		var states []string

		for p := range peers.All() {
			spec := p.TypedSpec()
			states = append(states, fmt.Sprintf("%s=%s via %s", spec.Label, spec.State, spec.Endpoint))

			if spec.State == kubespan.PeerStateUp {
				up++
			}
		}

		summary = fmt.Sprintf("%d of %d peers up: %s", up, len(states), strings.Join(states, ", "))

		if up < count {
			return errors.New(summary)
		}

		return nil
	})
	if err == nil {
		r.rec.Note("KubeSpan on %s: %s", n.Alias, summary)
	}

	return err
}

func (r *Run) expectFaultHits(ctx context.Context, st Step) error {
	r.mu.Lock()
	f, ok := r.active[st.Fault]
	r.mu.Unlock()

	if !ok || f.table == "" {
		return fmt.Errorf("fault %s is not an active network fault", st.Fault)
	}

	hits, err := nftHits(ctx, f.table)
	if err != nil {
		return err
	}

	want := max(st.Count, 1)
	r.rec.Note("the rules of fault %s dropped %d packets", st.Fault, hits)

	if hits < want {
		return fmt.Errorf("the rules of fault %s dropped %d packets, fewer than %d, so the fault was not exercised", st.Fault, hits, want)
	}

	return nil
}

func (r *Run) expectWorkload(ctx context.Context, name string, timeout time.Duration) error {
	switch name {
	case "counter":
		if r.counter == nil {
			return errors.New("the scenario does not run the counter workload")
		}

		r.counter.mu.Lock()
		start := r.counter.Max
		r.counter.mu.Unlock()

		return poll(ctx, timeout, 2*time.Second, func() error {
			r.counter.mu.Lock()
			now := r.counter.Max
			r.counter.mu.Unlock()

			if now <= start {
				return fmt.Errorf("the counter has not moved past %d", start)
			}

			r.rec.Note("the counter moved from %d to %d", start, now)

			return nil
		})
	case "web", "echo":
		port := map[string]int{"web": r.ports.web, "echo": r.ports.echo}[name]
		nodes := r.cl.Nodes

		if name == "echo" {
			nodes = r.cl.ControlPlanes()
		}

		return poll(ctx, timeout, 2*time.Second, func() error {
			for _, n := range nodes {
				body, err := httpGet(ctx, fmt.Sprintf("http://%s/hostname", hostPort(n.IP, port)))
				if err != nil {
					return fmt.Errorf("through %s: %w", n.Alias, err)
				}

				r.rec.Note("%s through %s answered from pod %s", name, n.Alias, strings.TrimSpace(body))
			}

			return nil
		})
	}

	return fmt.Errorf("workload %q has no check", name)
}

func (r *Run) outage(begin bool, probes []string) {
	if len(probes) == 0 {
		probes = []string{"api", "web", "counter", "echo"}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now()

	for _, p := range probes {
		ws := r.outages[p]

		if begin {
			r.outages[p] = append(ws, window{Start: now})

			continue
		}

		if len(ws) > 0 && ws[len(ws)-1].End.IsZero() {
			ws[len(ws)-1].End = now
		}
	}

	verb := map[bool]string{true: "begins", false: "ends"}[begin]
	r.eventLocked("outage", "an expected outage of %s %s", strings.Join(probes, ", "), verb)
}

var _ = strconv.Itoa
