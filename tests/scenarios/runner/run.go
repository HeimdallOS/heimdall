// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Options are the inputs of a run that do not come from the scenario file.
type Options struct {
	Talosctl string
	OutDir   string
	StateDir string
	// Attach names an attach file; empty means the runner creates a cluster.
	Attach        string
	Registry      string
	InstallerRepo string
	Versions      map[string]string
	ArtifactsDir  string
	CNIBundle     string
	CIDR          string
	ClusterName   string
	CPUs          string
	MemoryCP      int
	MemoryWorker  int
	DiskMiB       int
	KeepCluster   bool
	// LockWait is how long to wait for another run to release an attached cluster.
	LockWait   time.Duration
	Repository string
	Commit     string
	RunURL     string
}

// Event is one entry of the timeline of a run.
type Event struct {
	T    time.Time `json:"t"`
	Kind string    `json:"kind"`
	Text string    `json:"text"`
}

// Run is one execution of one scenario.
type Run struct {
	opts      Options
	sc        *Scenario
	cl        *Cluster
	rec       *Recorder
	id        string
	namespace string
	outDir    string
	workDir   string
	ports     struct{ counter, web, echo int }

	probes       map[string]*Probe
	counter      *CounterTracker
	counterNode  string
	writer       *Writer
	writerReport *WriterReport
	boots        *bootWatcher
	wg           sync.WaitGroup

	mu         sync.Mutex
	active     map[string]*activeFault
	outages    map[string][]window
	touched    map[string]map[string]int
	restoredAt time.Time
	events     []Event
	foreignLog []Event
	started    time.Time
}

func newRun(sc *Scenario, opts Options) (*Run, error) {
	h := fnv.New32a()
	fmt.Fprintf(h, "%s-%d", sc.ID, time.Now().UnixNano())

	id := fmt.Sprintf("%08x", h.Sum32())
	slug := strings.ReplaceAll(sc.ID, ".", "-")

	r := &Run{
		opts: opts, sc: sc, id: id,
		namespace: "scn-" + truncate(slug, 40) + "-" + id[:6],
		outDir:    filepath.Join(opts.OutDir, slug),
		active:    map[string]*activeFault{},
		outages:   map[string][]window{},
		touched:   map[string]map[string]int{},
		started:   time.Now(),
	}

	base := 30000 + int(h.Sum32()%800)*3
	r.ports.counter, r.ports.web, r.ports.echo = base, base+1, base+2
	r.workDir = filepath.Join(r.outDir, "work")

	if err := os.MkdirAll(r.workDir, 0o755); err != nil {
		return nil, fmt.Errorf("creating the work directory: %w", err)
	}

	return r, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return strings.TrimRight(s[:n], "-")
}

func (r *Run) outPath(name string) string { return filepath.Join(r.outDir, name) }

func (r *Run) writeWork(name, content string) (string, error) {
	path := filepath.Join(r.workDir, name)

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("writing %s: %w", name, err)
	}

	return path, nil
}

func (r *Run) event(kind, format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.eventLocked(kind, format, args...)
}

func (r *Run) eventLocked(kind, format string, args ...any) {
	e := Event{T: time.Now(), Kind: kind, Text: fmt.Sprintf(format, args...)}
	r.events = append(r.events, e)
}

// foreign records activity on the cluster that this run did not cause, such
// as a red-team attack or another operator on the shared stand.
func (r *Run) foreign(format string, args ...any) {
	e := Event{T: time.Now(), Kind: "foreign", Text: fmt.Sprintf(format, args...)}

	r.mu.Lock()
	r.foreignLog = append(r.foreignLog, e)
	r.events = append(r.events, e)
	r.mu.Unlock()

	if r.rec != nil {
		r.rec.Note("concurrent activity: %s", e.Text)
	}
}

func (r *Run) foreignSummary() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.foreignLog) == 0 {
		return ""
	}

	parts := make([]string, 0, 5)

	for i, e := range r.foreignLog {
		if i == 5 {
			parts = append(parts, fmt.Sprintf("and %d more", len(r.foreignLog)-5))

			break
		}

		parts = append(parts, e.T.UTC().Format("15:04:05")+" "+e.Text)
	}

	return strings.Join(parts, "; ")
}

// touch records that a step acted on a node: kind is reboot, config or fault.
func (r *Run) touch(alias, kind string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.touched[alias] == nil {
		r.touched[alias] = map[string]int{}
	}

	r.touched[alias][kind]++
}

func (r *Run) isTouched(alias, kind string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.touched[alias][kind] > 0
}

func (r *Run) expectedReboots(alias string) int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.touched[alias]["reboot"]
}

func (r *Run) outageWindows(probe string) []window {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]window(nil), r.outages[probe]...)
}

func (r *Run) inOutage(probe string, t time.Time) bool {
	for _, w := range r.outageWindows(probe) {
		if w.contains(t) {
			return true
		}
	}

	return false
}

func (r *Run) restoreTime() (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.restoredAt, !r.restoredAt.IsZero()
}

func (r *Run) resolveVersion(v string) (string, error) {
	if v == "" {
		v = "latest"
	}

	if tag, ok := r.opts.Versions[v]; ok {
		if tag == "" {
			return "", fmt.Errorf("version %q is not set; pass -version-%s", v, v)
		}

		return tag, nil
	}

	if strings.HasPrefix(v, "v") {
		return v, nil
	}

	return "", fmt.Errorf("version %q is neither latest, previous nor a tag", v)
}

func (r *Run) image(v string) (string, error) {
	tag, err := r.resolveVersion(v)
	if err != nil {
		return "", err
	}

	return r.opts.InstallerRepo + ":" + tag, nil
}

// blockedError marks a run that could not test the product, for example
// because the scenario cannot run on an attached cluster.
type blockedError struct{ error }

// Execute runs the scenario and returns its verdict.
func (r *Run) Execute(ctx context.Context) *Verdict {
	v := &Verdict{Scenario: r.sc, RunID: r.id, Started: r.started, Namespace: r.namespace}

	rec, err := NewRecorder(r.outPath("recording.cast"), r.sc.ID+": "+r.sc.Title)
	if err != nil {
		v.block(err)

		return v
	}

	r.rec = rec
	rec.Hide(r.opts.Talosctl, "talosctl")
	rec.Hide(r.workDir+"/", "")
	rec.Hide(r.outDir+"/", "")

	defer rec.Close() //nolint:errcheck

	rec.Say("Scenario %s: %s", r.sc.ID, r.sc.Title)

	err = r.execute(ctx, v)

	switch {
	case err == nil:
	case errors.As(err, new(blockedError)):
		v.block(err)
	default:
		v.fail(err.Error())
	}

	v.finish(r)
	rec.Say("Verdict: %s", strings.ToUpper(v.Verdict))

	for _, reason := range v.Reasons {
		rec.Note("  %s", reason)
	}

	return v
}

func (r *Run) execute(ctx context.Context, v *Verdict) error {
	if err := r.prepareCluster(ctx, v); err != nil {
		return err
	}

	runCtx, stopMonitors := context.WithCancel(ctx)
	monitorsStopped := false

	defer func() {
		if !monitorsStopped {
			stopMonitors()
			r.wg.Wait()
		}

		r.cleanup(ctx)
	}()

	r.rec.Say("Deploying the reference workloads")

	if err := r.deployWorkloads(ctx); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	if err := r.waitServing(ctx); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	r.startMonitors(runCtx)

	if !r.cl.Owned {
		r.watchForeignEvents(runCtx)
	}

	r.rec.Say("Measuring the cluster before the first step")

	if err := sleep(ctx, 60*time.Second); err != nil {
		return err
	}

	if r.runSteps(ctx, v) {
		r.runSuccessChecks(ctx, v)

		// The reboot-loop check needs the nodes to stay up for a while
		// after the last step.
		r.rec.Say("Watching the cluster for three more minutes")

		if err := sleep(ctx, 3*time.Minute); err != nil {
			return err
		}
	}

	stopMonitors()
	r.wg.Wait()

	monitorsStopped = true

	r.judgeInvariants(ctx, v)

	return nil
}

// runSteps runs the steps in order until one fails and reports whether all passed.
func (r *Run) runSteps(ctx context.Context, v *Verdict) bool {
	for i, st := range r.sc.Steps {
		res := r.timedStep(ctx, fmt.Sprintf("Step %d of %d: %s", i+1, len(r.sc.Steps), st.Title()), st)
		v.Steps = append(v.Steps, res)

		if !res.Passed {
			v.fail(fmt.Sprintf("step %d (%s) failed: %s", i+1, st.Title(), res.Error))

			return false
		}
	}

	return true
}

// runSuccessChecks runs every success check, also after one fails.
func (r *Run) runSuccessChecks(ctx context.Context, v *Verdict) {
	for i, st := range r.sc.Success {
		res := r.timedStep(ctx, fmt.Sprintf("Success check %d of %d: %s", i+1, len(r.sc.Success), st.Title()), st)
		v.Success = append(v.Success, res)

		if !res.Passed {
			v.fail(fmt.Sprintf("success check %d (%s) failed: %s", i+1, st.Title(), res.Error))
		}
	}
}

func (r *Run) judgeInvariants(ctx context.Context, v *Verdict) {
	r.rec.Say("Checking the invariants")

	// One last look at the nodes, so that a reboot in the final seconds counts.
	r.watchNodes(ctx)

	v.Invariants = r.checkInvariants(ctx)

	for _, inv := range v.Invariants {
		mark := "PASS"
		if !inv.Passed {
			mark = "FAIL"

			v.fail(fmt.Sprintf("invariant %s does not hold: %s", inv.Name, inv.Detail))
		}

		r.rec.Note("%s  %s: %s", mark, inv.Name, inv.Detail)
	}
}

func (r *Run) timedStep(ctx context.Context, title string, st Step) StepResult {
	r.rec.Say("%s", title)
	r.event("step", "%s", title)

	res := StepResult{Name: st.Title(), Started: time.Now()}

	err := r.runStep(ctx, st)

	res.Seconds = time.Since(res.Started).Seconds()
	res.Passed = err == nil

	if err != nil {
		res.Error = err.Error()
		r.rec.Note("\x1b[1;31mFAILED:\x1b[0m %v", err)
		r.event("step-failed", "%s: %v", st.Title(), err)
	}

	return res
}

// plannedNodes lists the nodes an owned cluster will have, so that faults
// can be set up before the cluster boots. talosctl cluster create gives the
// control planes the first addresses after the gateway, then the workers.
func plannedNodes(name, cidr string, topo Topology) ([]*Node, string, error) {
	prefix, err := parsePrefix(cidr)
	if err != nil {
		return nil, "", err
	}

	addr := prefix.Addr().Next()
	gateway := addr.String()

	var nodes []*Node

	for i := range topo.ControlPlanes + topo.Workers {
		addr = addr.Next()

		n := &Node{IP: addr.String(), Role: "controlplane"}

		if i < topo.ControlPlanes {
			n.Alias, n.Name = fmt.Sprintf("cp-%d", i+1), fmt.Sprintf("%s-controlplane-%d", name, i+1)
		} else {
			n.Role = "worker"
			n.Alias, n.Name = fmt.Sprintf("worker-%d", i-topo.ControlPlanes+1), fmt.Sprintf("%s-worker-%d", name, i-topo.ControlPlanes+1)
		}

		nodes = append(nodes, n)
	}

	return nodes, gateway, nil
}

func (r *Run) prepareCluster(ctx context.Context, v *Verdict) error {
	if r.opts.Attach != "" {
		return r.prepareAttached(ctx, v)
	}

	return r.prepareOwned(ctx, v)
}

// prepareAttached connects to an existing cluster and takes its lock. A
// cluster that cannot hold the scenario blocks the run rather than failing it.
func (r *Run) prepareAttached(ctx context.Context, v *Verdict) error {
	if !r.sc.Attachable {
		return blockedError{fmt.Errorf("scenario %s installs its own cluster state and cannot run on an attached cluster", r.sc.ID)}
	}

	cl, err := Attach(ctx, r.opts.Attach)
	if err != nil {
		return blockedError{err}
	}

	r.cl = cl
	r.setEnv()

	want := topologies[r.sc.Topology]
	if cps, ws := len(cl.ControlPlanes()), len(cl.Workers()); cps < want.ControlPlanes || ws < want.Workers {
		return blockedError{fmt.Errorf("scenario %s needs %d control plane nodes and %d workers (%s), and the attached cluster has %d and %d",
			r.sc.ID, want.ControlPlanes, want.Workers, r.sc.Topology, cps, ws)}
	}

	if err := r.lock(ctx); err != nil {
		return blockedError{err}
	}

	v.Cluster = "attached: " + r.cl.Name

	return nil
}

// prepareOwned boots a new QEMU cluster for the scenario, with the setup
// faults in place before the nodes boot.
func (r *Run) prepareOwned(ctx context.Context, v *Verdict) error {
	topo := topologies[r.sc.Topology]

	tag, err := r.resolveVersion(r.sc.Setup.Version)
	if err != nil {
		return blockedError{err}
	}

	v.Version = tag

	nodes, gateway, err := plannedNodes(r.opts.ClusterName, r.opts.CIDR, topo)
	if err != nil {
		return blockedError{err}
	}

	r.cl = &Cluster{Name: r.opts.ClusterName, StateDir: r.opts.StateDir, Nodes: nodes, Gateway: gateway, QEMU: true, Owned: true}

	for _, id := range r.sc.Setup.Faults {
		r.rec.Say("Setting up fault %s before the cluster boots", id)

		if err := r.inject(ctx, id); err != nil {
			return fmt.Errorf("setup: %w", err)
		}
	}

	r.rec.Say("Creating a %s cluster of HeimdallOS %s in QEMU", r.sc.Topology, tag)

	cl, err := Create(ctx, r.rec, CreateOptions{
		Talosctl: r.opts.Talosctl, StateDir: r.opts.StateDir, Name: r.opts.ClusterName, CIDR: r.opts.CIDR,
		WorkDir: r.workDir, InstallImage: r.opts.InstallerRepo + ":" + tag, Artifacts: filepath.Join(r.opts.ArtifactsDir, tag),
		CNIBundle: r.opts.CNIBundle, Registry: r.opts.Registry, Topology: topo, Setup: r.sc.Setup,
		CPUs: r.opts.CPUs, MemoryCP: r.opts.MemoryCP, MemoryWorker: r.opts.MemoryWorker, DiskMiB: r.opts.DiskMiB,
	})

	cl.Nodes = r.cl.Nodes
	if cl.Gateway == "" {
		cl.Gateway = r.cl.Gateway
	}

	cl.QEMU = true
	r.cl = cl

	if err == nil {
		// Load the state again so that the planned nodes get their power ports.
		err = cl.loadQEMUState(ctx)
	}

	r.setEnv()

	v.Cluster = fmt.Sprintf("QEMU, %s, %s", r.sc.Topology, r.opts.CIDR)

	if err != nil {
		r.cleanupCluster(ctx)

		return fmt.Errorf("setup: %w", err)
	}

	return nil
}

func (r *Run) setEnv() {
	os.Setenv("TALOSCONFIG", r.cl.Talosconfig) //nolint:errcheck
	os.Setenv("KUBECONFIG", r.cl.Kubeconfig)   //nolint:errcheck
}

const lockName = "heimdall-scenario-lock"

// lock takes a Lease on an attached cluster, so that two runs do not inject
// faults into the same cluster at once. Other actors, such as the red team,
// do not take it; their activity is recorded instead.
func (r *Run) lock(ctx context.Context) error {
	leases := r.cl.kube.CoordinationV1().Leases("default")
	holder := "scenario-" + r.id
	duration := int32((r.sc.Duration.Duration + 30*time.Minute).Seconds())

	return poll(ctx, max(r.opts.LockWait, time.Second), 15*time.Second, func() error {
		now := metav1.NewMicroTime(time.Now())

		lease, err := leases.Get(ctx, lockName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			_, err = leases.Create(ctx, &coordinationv1.Lease{
				ObjectMeta: metav1.ObjectMeta{Name: lockName},
				Spec: coordinationv1.LeaseSpec{
					HolderIdentity: &holder, LeaseDurationSeconds: &duration,
					AcquireTime: &now, RenewTime: &now,
				},
			}, metav1.CreateOptions{})
			if err != nil {
				return fmt.Errorf("creating lease %s: %w", lockName, err)
			}

			return nil
		}

		if err != nil {
			return fmt.Errorf("reading lease %s: %w", lockName, err)
		}

		s := lease.Spec
		if s.HolderIdentity != nil && *s.HolderIdentity != holder && s.RenewTime != nil && s.LeaseDurationSeconds != nil &&
			time.Since(s.RenewTime.Time) < time.Duration(*s.LeaseDurationSeconds)*time.Second {
			return fmt.Errorf("the cluster is held by %s until %s", *s.HolderIdentity,
				s.RenewTime.Add(time.Duration(*s.LeaseDurationSeconds)*time.Second).UTC().Format(time.RFC3339))
		}

		lease.Spec.HolderIdentity, lease.Spec.LeaseDurationSeconds = &holder, &duration
		lease.Spec.AcquireTime, lease.Spec.RenewTime = &now, &now

		if _, err := leases.Update(ctx, lease, metav1.UpdateOptions{}); err != nil {
			return fmt.Errorf("taking lease %s: %w", lockName, err)
		}

		return nil
	})
}

func (r *Run) unlock(ctx context.Context) {
	leases := r.cl.kube.CoordinationV1().Leases("default")

	lease, err := leases.Get(ctx, lockName, metav1.GetOptions{})
	if err == nil && lease.Spec.HolderIdentity != nil && *lease.Spec.HolderIdentity == "scenario-"+r.id {
		_ = leases.Delete(ctx, lockName, metav1.DeleteOptions{}) //nolint:errcheck
	}
}

// watchForeignEvents records warning events outside the namespace of this
// run, on clusters shared with other actors.
func (r *Run) watchForeignEvents(ctx context.Context) {
	r.wg.Add(1)

	go func() {
		defer r.wg.Done()

		seen := map[string]bool{}
		since := time.Now()

		for {
			if err := sleep(ctx, 30*time.Second); err != nil {
				return
			}

			list, err := r.cl.kube.CoreV1().Events("").List(ctx, metav1.ListOptions{FieldSelector: "type=Warning"})
			if err != nil {
				continue
			}

			for _, warning := range r.newForeignWarnings(list.Items, seen, since) {
				r.foreign("%s", warning)
			}
		}
	}()
}

// newForeignWarnings sums up the warning events outside the namespace of
// this run that were not seen before, such as "BackOff Pod/x in ns (3 times)".
func (r *Run) newForeignWarnings(events []corev1.Event, seen map[string]bool, since time.Time) []string {
	counts := map[string]int{}

	for _, e := range events {
		if e.Namespace == r.namespace || seen[string(e.UID)] || eventTime(e).Before(since) {
			continue
		}

		seen[string(e.UID)] = true
		counts[fmt.Sprintf("%s %s/%s in %s", e.Reason, e.InvolvedObject.Kind, e.InvolvedObject.Name, e.Namespace)]++
	}

	out := make([]string, 0, len(counts))
	for k, n := range counts {
		out = append(out, fmt.Sprintf("warning event %s (%d times)", k, n))
	}

	sort.Strings(out)

	return out
}

func eventTime(e corev1.Event) time.Time {
	switch {
	case !e.LastTimestamp.IsZero():
		return e.LastTimestamp.Time
	case !e.EventTime.IsZero():
		return e.EventTime.Time
	default:
		return e.CreationTimestamp.Time
	}
}

// cleanup collects the evidence and returns the cluster to its owner.
func (r *Run) cleanup(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)

	r.revertAll(ctx)
	r.collectEvidence(ctx)

	if !r.cl.Owned {
		r.removeWorkloads(ctx)
		r.unlock(ctx)

		return
	}

	r.cleanupCluster(ctx)
}

func (r *Run) cleanupCluster(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)

	r.revertAll(ctx)

	if r.opts.KeepCluster {
		r.rec.Say("Keeping the cluster %s, as asked", r.cl.Name)

		return
	}

	r.rec.Say("Saving the node logs and removing the cluster")

	if err := r.cl.Destroy(ctx, r.rec, r.opts.Talosctl, r.outDir); err != nil {
		r.rec.Note("cannot destroy the cluster: %v", err)
	}
}

// collectEvidence saves the state of the cluster for whoever reads the verdict.
func (r *Run) collectEvidence(ctx context.Context) {
	r.rec.Say("Collecting the state of the cluster")

	save := func(name string, bin string, args ...string) {
		out, err := Quiet(ctx, 2*time.Minute, bin, args...)
		if err != nil {
			out += "\n" + err.Error()
		}

		_ = os.WriteFile(r.outPath(name), []byte(out), 0o644) //nolint:errcheck
	}

	save("nodes.txt", "kubectl", "get", "nodes", "-o", "wide")
	save("pods.txt", "kubectl", "get", "pods", "-A", "-o", "wide")
	save("events.txt", "kubectl", "get", "events", "-A", "--sort-by=.lastTimestamp")

	if cp, err := r.firstReachable(ctx, r.cl.ControlPlanes()); err == nil {
		save("etcd-members.txt", r.opts.Talosctl, "-e", cp.IP, "-n", cp.IP, "etcd", "members")
		save("versions.txt", r.opts.Talosctl, "-e", cp.IP, "-n", strings.Join(IPs(r.cl.Nodes), ","), "version")
		save("services.txt", r.opts.Talosctl, "-e", cp.IP, "-n", strings.Join(IPs(r.cl.Nodes), ","), "services")
	}
}
