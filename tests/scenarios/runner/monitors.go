// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cosi-project/runtime/pkg/resource"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/siderolabs/talos/pkg/machinery/resources/config"
)

// Sample is one result of a probe.
type Sample struct {
	T   time.Time `json:"t"`
	OK  bool      `json:"ok"`
	Err string    `json:"err,omitempty"`
}

// Probe keeps the results of one availability probe.
type Probe struct {
	Name    string
	mu      sync.Mutex
	samples []Sample
}

func (p *Probe) add(ok bool, err error) {
	s := Sample{T: time.Now(), OK: ok}
	if err != nil {
		s.Err = err.Error()
	}

	p.mu.Lock()
	p.samples = append(p.samples, s)
	p.mu.Unlock()
}

func (p *Probe) snapshot() []Sample {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]Sample(nil), p.samples...)
}

// window is a time span; an open window has a zero end.
type window struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

func (w window) contains(t time.Time) bool {
	return !t.Before(w.Start) && (w.End.IsZero() || !t.After(w.End))
}

// ProbeStats summarises a probe outside the expected outages.
type ProbeStats struct {
	Samples      int     `json:"samples"`
	Failed       int     `json:"failed"`
	Availability float64 `json:"availability_percent"`
	// LongestOutage is the longest run of failed samples, in seconds.
	LongestOutage float64 `json:"longest_outage_seconds"`
	// ExpectedOutageSamples counts samples inside declared outages, which do
	// not count against availability.
	ExpectedOutageSamples int    `json:"expected_outage_samples"`
	FirstError            string `json:"first_error,omitempty"`
}

func (p *Probe) stats(outages []window) ProbeStats {
	var (
		st        ProbeStats
		failStart time.Time
	)

	for _, s := range p.snapshot() {
		expected := false

		for _, w := range outages {
			if w.contains(s.T) {
				expected = true
			}
		}

		if expected {
			st.ExpectedOutageSamples++
			failStart = time.Time{}

			continue
		}

		st.Samples++

		if s.OK {
			failStart = time.Time{}

			continue
		}

		st.Failed++

		if st.FirstError == "" {
			st.FirstError = s.Err
		}

		if failStart.IsZero() {
			failStart = s.T
		}

		if d := s.T.Sub(failStart).Seconds(); d > st.LongestOutage {
			st.LongestOutage = d
		}
	}

	st.Availability = 100

	if st.Samples > 0 {
		st.Availability = 100 * float64(st.Samples-st.Failed) / float64(st.Samples)
	}

	return st
}

var probeHTTP = &http.Client{Timeout: 2 * time.Second}

func httpGet(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}

	resp, err := probeHTTP.Do(req)
	if err != nil {
		return "", err
	}

	defer resp.Body.Close() //nolint:errcheck

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s answered %s", url, resp.Status)
	}

	return string(body), nil
}

// apiReady asks the API servers of up to three control plane nodes for
// /readyz, starting at a different node each time, the way a load balancer
// with health checks would send a client to a ready API server.
func (r *Run) apiReady(ctx context.Context, tick int) error {
	cps := r.cl.ControlPlanes()

	var lastErr error

	for i := 0; i < len(cps) && i < 3; i++ {
		n := cps[(tick+i)%len(cps)]

		cs, err := r.cl.directClient(n)
		if err != nil {
			return err
		}

		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err = cs.Discovery().RESTClient().Get().AbsPath("/readyz").Do(pctx).Raw()
		cancel()

		if err == nil {
			return nil
		}

		lastErr = fmt.Errorf("%s: %w", n.Alias, err)
	}

	return lastErr
}

// viaNodes requests path on port through up to three nodes, starting at a
// different node each time, the way a load balancer with health checks would.
func viaNodes(ctx context.Context, nodes []*Node, tick int, port int, path string) (string, error) {
	var lastErr error

	for i := 0; i < len(nodes) && i < 3; i++ {
		n := nodes[(tick+i)%len(nodes)]

		body, err := httpGet(ctx, fmt.Sprintf("http://%s%s", hostPort(n.IP, port), path))
		if err == nil {
			return body, nil
		}

		lastErr = err
	}

	return "", lastErr
}

// CounterTracker checks the stateful counter.
type CounterTracker struct {
	mu        sync.Mutex
	Max       int64     `json:"max"`
	Reads     int       `json:"reads"`
	Losses    []string  `json:"losses,omitempty"`
	LastRead  time.Time `json:"last_read"`
	readTimes []time.Time
}

func (c *CounterTracker) observe(v int64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.Reads++
	c.LastRead = time.Now()
	c.readTimes = append(c.readTimes, c.LastRead)

	if v < c.Max {
		c.Losses = append(c.Losses, fmt.Sprintf("%s: read %d after %d had been read, so %d acknowledged increments were lost",
			c.LastRead.UTC().Format(time.RFC3339), v, c.Max, c.Max-v))

		return
	}

	c.Max = v
}

// startMonitors starts the probes, the writer and the watchers. They run until
// ctx ends.
func (r *Run) startMonitors(ctx context.Context) {
	r.probes = map[string]*Probe{"api": {Name: "api"}}

	if r.hasWorkload("web") {
		r.probes["web"] = &Probe{Name: "web"}
	}

	if r.hasWorkload("counter") {
		r.probes["counter"] = &Probe{Name: "counter"}
		r.counter = &CounterTracker{}
	}

	if r.hasWorkload("echo") {
		r.probes["echo"] = &Probe{Name: "echo"}
	}

	every := func(d time.Duration, f func(tick int)) {
		r.wg.Add(1)

		go func() {
			defer r.wg.Done()

			t := time.NewTicker(d)
			defer t.Stop()

			for tick := 0; ; tick++ {
				f(tick)

				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}

	every(time.Second, func(tick int) {
		err := r.apiReady(ctx, tick)
		r.probes["api"].add(err == nil, err)
	})

	if p := r.probes["web"]; p != nil {
		every(time.Second, func(tick int) {
			_, err := viaNodes(ctx, r.cl.Nodes, tick, r.ports.web, "/hostname")
			p.add(err == nil, err)
		})
	}

	if p := r.probes["echo"]; p != nil {
		every(time.Second, func(tick int) {
			// Only through the control plane nodes, so that the request
			// crosses the network to the node the echo pod runs on.
			_, err := viaNodes(ctx, r.cl.ControlPlanes(), tick, r.ports.echo, "/hostname")
			p.add(err == nil, err)
		})
	}

	if p := r.probes["counter"]; p != nil {
		every(2*time.Second, func(tick int) {
			body, err := viaNodes(ctx, r.cl.Nodes, tick, r.ports.counter, "/counter")
			if err == nil {
				v, perr := strconv.ParseInt(strings.TrimSpace(body), 10, 64)
				if perr != nil {
					err = fmt.Errorf("the counter answered %q, which is not a number", body)
				} else {
					r.counter.observe(v)
				}
			}

			p.add(err == nil, err)
		})
	}

	if r.writer != nil {
		r.wg.Add(1)

		go func() {
			defer r.wg.Done()

			r.writer.run(ctx)
		}()
	}

	r.boots = newBootWatcher()

	every(10*time.Second, func(int) { r.watchNodes(ctx) })
}

// bootWatcher records the boot IDs and machine configuration versions of
// every node, to find reboots and configuration changes.
type bootWatcher struct {
	mu      sync.Mutex
	boots   map[string][]bootRecord
	configs map[string]string
}

type bootRecord struct {
	T  time.Time `json:"t"`
	ID string    `json:"boot_id"`
}

func newBootWatcher() *bootWatcher {
	return &bootWatcher{boots: map[string][]bootRecord{}, configs: map[string]string{}}
}

func (r *Run) watchNodes(ctx context.Context) {
	var wg sync.WaitGroup

	for _, n := range r.cl.Nodes {
		wg.Add(1)

		go func() {
			defer wg.Done()

			nctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()

			c, err := r.cl.Talos(nctx, n)
			if err != nil {
				return
			}

			rc, err := c.Read(nctx, "/proc/sys/kernel/random/boot_id")
			if err != nil {
				return
			}

			raw, err := io.ReadAll(rc)
			_ = rc.Close() //nolint:errcheck

			if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
				return
			}

			id := strings.TrimSpace(string(raw))

			r.boots.mu.Lock()
			hist := r.boots.boots[n.Alias]
			rebooted := len(hist) > 0 && hist[len(hist)-1].ID != id

			if len(hist) == 0 || rebooted {
				r.boots.boots[n.Alias] = append(hist, bootRecord{T: time.Now(), ID: id})

				if len(hist) > 0 {
					r.event("reboot", "%s booted again (boot ID %s)", n.Alias, id[:8])
				}
			}
			r.boots.mu.Unlock()

			res, err := c.COSI.Get(nctx, resource.NewMetadata(config.NamespaceName, config.MachineConfigType, config.ActiveID, resource.VersionUndefined))
			if err != nil {
				return
			}

			version := res.Metadata().Version().String()

			r.boots.mu.Lock()
			prev, seen := r.boots.configs[n.Alias]
			r.boots.configs[n.Alias] = version
			r.boots.mu.Unlock()

			// Resource versions start again after a boot, so a change across
			// a reboot says nothing about who changed the configuration.
			if seen && !rebooted && prev != version && !r.isTouched(n.Alias, "config") {
				r.foreign("machine configuration of %s changed from version %s to %s, but no step of this scenario changed it", n.Alias, prev, version)
			}
		}()
	}

	wg.Wait()
}

// Writer is the etcd-heavy client: it creates a ConfigMap with a 1 KiB payload
// five times a second and remembers every write the API acknowledged.
type Writer struct {
	r       *Run
	mu      sync.Mutex
	seq     int
	acked   []writeRecord
	failed  int
	maxGap  time.Duration
	lastOK  time.Time
	marks   map[string]int
	payload string
}

type writeRecord struct {
	Seq int
	T   time.Time
}

func newWriter(r *Run) *Writer {
	return &Writer{r: r, marks: map[string]int{}, payload: strings.Repeat("x", 1024)}
}

func (w *Writer) run(ctx context.Context) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}

		w.mu.Lock()
		w.seq++
		seq := w.seq
		w.mu.Unlock()

		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:   fmt.Sprintf("w-%07d", seq),
				Labels: map[string]string{"heimdallos.dev/writer": w.r.id},
			},
			Data: map[string]string{"seq": strconv.Itoa(seq), "payload": w.payload},
		}

		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := w.r.cl.kube.CoreV1().ConfigMaps(w.r.namespace).Create(wctx, cm, metav1.CreateOptions{})
		cancel()

		now := time.Now()

		w.mu.Lock()
		if err == nil || apierrors.IsAlreadyExists(err) {
			if err == nil {
				w.acked = append(w.acked, writeRecord{Seq: seq, T: now})
			}

			if !w.lastOK.IsZero() && !w.r.inOutage("api", w.lastOK) {
				if gap := now.Sub(w.lastOK); gap > w.maxGap {
					w.maxGap = gap
				}
			}

			w.lastOK = now
		} else {
			w.failed++
		}
		w.mu.Unlock()
	}
}

// mark remembers the last acknowledged write under a name, for example
// before an etcd snapshot.
func (w *Writer) mark(name string) int {
	w.mu.Lock()
	defer w.mu.Unlock()

	last := 0
	if len(w.acked) > 0 {
		last = w.acked[len(w.acked)-1].Seq
	}

	w.marks[name] = last

	return last
}

// WriterReport is the result of the check of acknowledged writes.
type WriterReport struct {
	Acknowledged int     `json:"acknowledged"`
	Failed       int     `json:"failed"`
	Missing      []int   `json:"missing,omitempty"`
	MaxGap       float64 `json:"max_gap_seconds"`
	// LostAfterRestore counts writes acknowledged after the snapshot that the
	// restore from that snapshot was expected to drop.
	LostAfterRestore int    `json:"lost_after_restore,omitempty"`
	Error            string `json:"error,omitempty"`
}

// verify lists the ConfigMaps and reports acknowledged writes that are gone.
func (w *Writer) verify(ctx context.Context) WriterReport {
	w.mu.Lock()
	acked := append([]writeRecord(nil), w.acked...)
	rep := WriterReport{Acknowledged: len(acked), Failed: w.failed, MaxGap: w.maxGap.Seconds()}
	restoreFrom, restored := w.marks["snapshot"]
	restoreAt, haveRestore := w.r.restoreTime()
	w.mu.Unlock()

	present := map[int]bool{}
	cont := ""

	for {
		list, err := w.r.cl.kube.CoreV1().ConfigMaps(w.r.namespace).List(ctx, metav1.ListOptions{
			LabelSelector: "heimdallos.dev/writer=" + w.r.id, Limit: 2000, Continue: cont,
		})
		if err != nil {
			rep.Error = fmt.Sprintf("cannot list the written ConfigMaps: %v", err)

			return rep
		}

		for _, cm := range list.Items {
			if v, err := strconv.Atoi(cm.Data["seq"]); err == nil {
				present[v] = true
			}
		}

		cont = list.Continue
		if cont == "" {
			break
		}
	}

	for _, a := range acked {
		if present[a.Seq] {
			continue
		}

		// A restore from a snapshot drops what was written after the
		// snapshot was taken and before the restore; that is its recovery
		// point, not a loss.
		if restored && haveRestore && a.Seq > restoreFrom && a.T.Before(restoreAt) {
			rep.LostAfterRestore++

			continue
		}

		rep.Missing = append(rep.Missing, a.Seq)
	}

	sort.Ints(rep.Missing)

	return rep
}
