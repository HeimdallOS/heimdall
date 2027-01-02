// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// TestScenariosInRepository loads every scenario file, so a broken scenario
// fails in the unit tests and not hours into a nightly run.
func TestScenariosInRepository(t *testing.T) {
	all, err := LoadScenarios("..")
	if err != nil {
		t.Fatal(err)
	}

	if len(all) < 8 {
		t.Fatalf("found %d scenarios, want at least 8", len(all))
	}

	for _, sc := range all {
		nodes, _, err := plannedNodes("test", "172.20.10.0/24", topologies[sc.Topology])
		if err != nil {
			t.Fatal(err)
		}

		dir := t.TempDir()
		r := &Run{sc: sc, cl: &Cluster{Nodes: nodes}, workDir: dir, outDir: dir, opts: Options{
			InstallerRepo: "registry.example/installer",
			Versions:      map[string]string{"latest": "v1.1.0", "previous": "v1.0.0"},
		}}

		for _, st := range append(sc.Steps, sc.Success...) {
			for _, a := range st.Args {
				if _, err := r.expand(st, a); err != nil {
					t.Errorf("%s: step %q: %v", sc.ID, st.Title(), err)
				}
			}
		}
	}
}

func TestParseInvariant(t *testing.T) {
	for text, want := range map[string]invariant{
		"api.available >= 99%":       {Name: "api.available", Op: ">=", Value: 99, Unit: "%"},
		"etcd.writes-max-gap <= 30s": {Name: "etcd.writes-max-gap", Op: "<=", Value: 30, Unit: "s"},
		"etcd.writes-max-gap <= 2m":  {Name: "etcd.writes-max-gap", Op: "<=", Value: 120, Unit: "s"},
		"workloads.no-data-loss":     {Name: "workloads.no-data-loss"},
	} {
		got, err := parseInvariant(text)
		if err != nil {
			t.Errorf("%q: %v", text, err)

			continue
		}

		got.Text = ""
		if got != want {
			t.Errorf("%q: got %+v, want %+v", text, got, want)
		}
	}

	for _, bad := range []string{"api.available", "workloads.no-data-loss >= 1%", "nonsense", "api.available <= 99%"} {
		if _, err := parseInvariant(bad); err == nil {
			t.Errorf("%q: parsed, want an error", bad)
		}
	}
}

func TestProbeStatsSkipsExpectedOutages(t *testing.T) {
	start := time.Now()
	p := &Probe{}

	for i := range 100 {
		p.samples = append(p.samples, Sample{T: start.Add(time.Duration(i) * time.Second), OK: i < 40 || i >= 60})
	}

	st := p.stats(nil)
	if st.Failed != 20 || st.Availability != 80 || st.LongestOutage != 19 {
		t.Fatalf("without outages: %+v", st)
	}

	st = p.stats([]window{{Start: start.Add(40 * time.Second), End: start.Add(59 * time.Second)}})
	if st.Failed != 0 || st.Availability != 100 || st.ExpectedOutageSamples != 20 {
		t.Fatalf("with the outage declared: %+v", st)
	}
}

func TestCounterTrackerFindsLoss(t *testing.T) {
	c := &CounterTracker{}
	for _, v := range []int64{1, 2, 5, 5, 7} {
		c.observe(v)
	}

	if len(c.Losses) != 0 {
		t.Fatalf("unexpected loss: %v", c.Losses)
	}

	c.observe(3)

	if len(c.Losses) != 1 || c.Max != 7 {
		t.Fatalf("a lower value after 7 must be a loss: %+v", c)
	}
}

func TestPlannedNodes(t *testing.T) {
	nodes, gw, err := plannedNodes("scn-x", "172.20.10.0/24", Topology{3, 2})
	if err != nil {
		t.Fatal(err)
	}

	if gw != "172.20.10.1" || len(nodes) != 5 {
		t.Fatalf("gateway %s, %d nodes", gw, len(nodes))
	}

	if nodes[0].Alias != "cp-1" || nodes[0].IP != "172.20.10.2" || nodes[0].Name != "scn-x-controlplane-1" {
		t.Errorf("first node: %+v", nodes[0])
	}

	if nodes[4].Alias != "worker-2" || nodes[4].IP != "172.20.10.6" || nodes[4].Role != "worker" {
		t.Errorf("last node: %+v", nodes[4])
	}
}

// TestMergeWritesSchemaFields checks the fields that reports/schema.json of
// the website requires, and the share verified live.
func TestMergeWritesSchemaFields(t *testing.T) {
	dir := t.TempDir()
	inv := filepath.Join(dir, "inventory.yaml")

	if err := os.WriteFile(inv, []byte("categories:\n  api_method:\n    - id: api.a\n    - id: api.b\n    - id: api.c\n    - id: api.d\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	commit := "0123456789abcdef0123456789abcdef01234567"

	var inputs []string

	for i, verdict := range []string{"pass", "fail"} {
		sub := filepath.Join(dir, verdict)
		v := &Verdict{ID: "area.s" + verdict, Title: "t", Covers: []string{[]string{"api.a", "api.?"}[i]}, Verdict: verdict, Finished: time.Now()}

		if err := v.write(sub, Options{Commit: commit, Repository: "HeimdallOS/heimdall", RunURL: "https://github.com/HeimdallOS/heimdall/actions/runs/1/job/2"}); err != nil {
			t.Fatal(err)
		}

		inputs = append(inputs, filepath.Join(sub, "verdict.json"))
	}

	out := filepath.Join(dir, "report.json")
	if err := Merge(inputs, inv, out, "Scenario tests"); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}

	var rep map[string]any
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}

	for _, field := range []string{"schema", "id", "version", "commit", "date", "suites", "scenarios", "coverage"} {
		if _, ok := rep[field]; !ok {
			t.Errorf("the report lacks the required field %q", field)
		}
	}

	if rep["schema"].(float64) != 1 || rep["commit"] != commit {
		t.Errorf("schema %v, commit %v", rep["schema"], rep["commit"])
	}

	if len(rep["scenarios"].([]any)) != 2 {
		t.Errorf("scenarios: %v", rep["scenarios"])
	}

	cov := rep["coverage"].(map[string]any)
	if cov["percent"].(float64) != 25 {
		t.Errorf("only the passing scenario counts, so 1 of 4 elements is verified live; got %v", cov["percent"])
	}

	if runs := rep["runs"].([]any); len(runs) != 1 || runs[0] != "https://github.com/HeimdallOS/heimdall/actions/runs/1" {
		t.Errorf("runs: %v", runs)
	}
}

// TestAttachStandFile reads the stand.json that the security stand writes.
func TestAttachStandFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "creds"), 0o700); err != nil {
		t.Fatal(err)
	}

	kubeconfig := `apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://10.15.0.2:6443"}}]
users: [{name: u, user: {token: x}}]
contexts: [{name: c, context: {cluster: c, user: u}}]
current-context: c
`
	if err := os.WriteFile(filepath.Join(dir, "creds", "admin.kubeconfig"), []byte(kubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}

	stand := filepath.Join(dir, "stand.json")
	if err := os.WriteFile(stand, []byte(`{"line": "v1.15", "cluster": "redteam-v1-15", "controlplanes": ["10.15.0.2"], "workers": ["10.15.0.3"], "cidr": "10.15.0.0/24"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Attach(t.Context(), stand)
	// There is no QEMU state in the temporary directory, so attaching must
	// fail on reading it, after the stand file was understood.
	if err == nil || !strings.Contains(err.Error(), `cluster "redteam-v1-15"`) {
		t.Fatalf("got %v, want an error about the missing state of redteam-v1-15", err)
	}
}

func TestViaNodesReachesWorkerWhenControlPlanesAreDown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("healthy"))
	}))
	defer server.Close()

	host, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}

	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}

	nodes := []*Node{{IP: "127.0.0.2"}, {IP: "127.0.0.3"}, {IP: "127.0.0.4"}, {IP: host}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	body, err := viaNodes(ctx, nodes, 0, port, "/")
	if err != nil || body != "healthy" {
		t.Fatalf("probe never reached the healthy worker: body=%q, error=%v", body, err)
	}
}

func TestWriterFailsOverWithoutDuplicatingAnUnacknowledgedWrite(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		t.Run(strconv.FormatBool(duplicate), func(t *testing.T) {
			requests := 0
			dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests++
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
			}))
			defer dead.Close()
			healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var cm corev1.ConfigMap
				if err := json.NewDecoder(req.Body).Decode(&cm); err != nil {
					t.Error(err)
				}
				if cm.Name != "w-0000001" {
					t.Errorf("retried a different object: %s", cm.Name)
				}
				w.Header().Set("Content-Type", "application/json")
				if duplicate {
					w.WriteHeader(http.StatusConflict)
					_ = json.NewEncoder(w).Encode(&metav1.Status{Status: "Failure", Reason: metav1.StatusReasonAlreadyExists, Code: http.StatusConflict})
				} else {
					_ = json.NewEncoder(w).Encode(&cm)
				}
			}))
			defer healthy.Close()
			cl := &Cluster{Nodes: []*Node{{IP: "dead", Role: "controlplane"}, {IP: "healthy", Role: "controlplane"}}, direct: map[string]*kubernetes.Clientset{}}
			for name, address := range map[string]string{"dead": dead.URL, "healthy": healthy.URL} {
				cs, err := kubernetes.NewForConfig(&rest.Config{Host: address, ContentConfig: rest.ContentConfig{ContentType: "application/json"}})
				if err != nil {
					t.Fatal(err)
				}
				cl.direct[name] = cs
			}
			writer := newWriter(&Run{cl: cl, namespace: "test"})
			err := writer.create(t.Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "w-0000001"}})
			if duplicate && !apierrors.IsAlreadyExists(err) || !duplicate && err != nil {
				t.Fatalf("unexpected result: %v", err)
			}
			if requests != 1 || writer.preferred != 1 {
				t.Fatalf("failed API was not replaced: requests=%d, preferred=%d", requests, writer.preferred)
			}
		})
	}
}
