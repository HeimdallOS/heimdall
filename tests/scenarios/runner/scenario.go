// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// Scenario is one scenario file, tests/scenarios/<area>/<name>.yaml.
type Scenario struct {
	ID       string   `yaml:"id"`
	Title    string   `yaml:"title"`
	Covers   []string `yaml:"covers"`
	Level    string   `yaml:"level"`
	Topology string   `yaml:"topology"`
	// Attachable says that the scenario may run on a cluster it did not
	// create, such as the long-lived stand. A scenario which installs a
	// particular version, or which destroys disks, is not attachable.
	Attachable bool     `yaml:"attachable"`
	Setup      Setup    `yaml:"setup"`
	Faults     []Fault  `yaml:"faults"`
	Steps      []Step   `yaml:"steps"`
	Invariants []string `yaml:"invariants"`
	Success    []Step   `yaml:"success"`
	Evidence   []string `yaml:"evidence"`
	Duration   Duration `yaml:"duration"`
	Schedule   []string `yaml:"schedule"`
	path       string
	invariants []invariant
}

// Setup is the state the cluster is brought to before the steps run.
type Setup struct {
	// Version is the HeimdallOS version to install: "latest", "previous" or a tag.
	Version   string     `yaml:"version"`
	Workloads []Workload `yaml:"workloads"`
	KubeSpan  bool       `yaml:"kubespan"`
	// Patches are machine configuration patches for every node, as YAML documents.
	Patches             []string `yaml:"patches"`
	ControlPlanePatches []string `yaml:"controlplane-patches"`
	WorkerPatches       []string `yaml:"worker-patches"`
	// Faults lists faults that are injected before the cluster is created and
	// stay for the whole run, such as a firewall in front of a node.
	Faults []string `yaml:"faults"`
}

// Workload is one reference workload. In YAML it is either a name or a map
// with the name and the node it is pinned to.
type Workload struct {
	Name string `yaml:"name"`
	Node string `yaml:"node"`
}

// UnmarshalYAML accepts both "counter" and {name: counter, node: worker-1}.
func (w *Workload) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		w.Name = value.Value

		return nil
	}

	type plain Workload

	if err := value.Decode((*plain)(w)); err != nil {
		return fmt.Errorf("line %d: reading the workload: %w", value.Line, err)
	}

	return nil
}

// Fault is one entry of the fault library applied to the cluster.
type Fault struct {
	ID   string `yaml:"id"`
	Type string `yaml:"type"`
	// Targets are the nodes the fault acts on.
	Targets []string `yaml:"targets"`
	// Peers are the other side of a network fault; empty means every other node.
	Peers []string `yaml:"peers"`
	// Duration reverts the fault automatically after this time; zero keeps it
	// until a revert step.
	Duration Duration          `yaml:"duration"`
	Params   map[string]string `yaml:"params"`
}

// Step is one action of a scenario, written in the terms an operator uses.
type Step struct {
	Name   string   `yaml:"name"`
	Do     string   `yaml:"do"`
	Nodes  []string `yaml:"nodes"`
	Fault  string   `yaml:"fault"`
	Args   []string `yaml:"args"`
	Expect string   `yaml:"expect"`
	// OutputContains and OutputNotContains check the output of a command.
	OutputContains    []string `yaml:"output-contains"`
	OutputNotContains []string `yaml:"output-not-contains"`
	Timeout           Duration `yaml:"timeout"`
	Version           string   `yaml:"version"`
	Service           string   `yaml:"service"`
	State             string   `yaml:"state"`
	Count             int      `yaml:"count"`
	Probes            []string `yaml:"probes"`
	Duration          Duration `yaml:"duration"`
	// Patch is a machine configuration patch, written to a file that the
	// arguments refer to as {{patch}}.
	Patch string `yaml:"patch"`
	// File names a file in the output directory, such as an etcd snapshot.
	File string `yaml:"file"`
	// HideOutput keeps the output of a command out of the recording, for
	// commands that print secrets, such as the machine configuration.
	HideOutput bool `yaml:"hide-output"`
	// Workload names the reference workload a workload check is about.
	Workload string `yaml:"workload"`
}

// Title returns the text shown for the step in the recording and the verdict.
func (s Step) Title() string {
	if s.Name != "" {
		return s.Name
	}

	parts := []string{s.Do}
	if s.Fault != "" {
		parts = append(parts, s.Fault)
	}

	if len(s.Nodes) > 0 {
		parts = append(parts, strings.Join(s.Nodes, ","))
	}

	if len(s.Args) > 0 {
		parts = append(parts, strings.Join(s.Args, " "))
	}

	return strings.Join(parts, " ")
}

// Duration is a time.Duration written as "90m" in YAML.
type Duration struct{ time.Duration }

// UnmarshalYAML parses a Go duration string.
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	if value.Value == "" {
		return nil
	}

	parsed, err := time.ParseDuration(value.Value)
	if err != nil {
		return fmt.Errorf("line %d: %q is not a duration such as 90s or 15m: %w", value.Line, value.Value, err)
	}

	d.Duration = parsed

	return nil
}

// MarshalYAML writes the duration back as a string.
func (d Duration) MarshalYAML() (any, error) { return d.String(), nil }

var idPattern = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)

// LoadScenario reads and checks one scenario file.
func LoadScenario(path string) (*Scenario, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading scenario: %w", err)
	}

	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)

	var s Scenario
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	s.path = path

	if err := s.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	return &s, nil
}

// LoadScenarios reads every scenario file under dir. Files without an id,
// such as descriptions of the format, are skipped.
func LoadScenarios(dir string) ([]*Scenario, error) {
	var out []*Scenario

	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() || filepath.Ext(path) != ".yaml" {
			return nil
		}

		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading scenario: %w", err)
		}

		var head struct {
			ID string `yaml:"id"`
		}

		if yaml.Unmarshal(raw, &head) != nil || head.ID == "" {
			return nil
		}

		s, err := LoadScenario(path)
		if err != nil {
			return err
		}

		out = append(out, s)

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("reading scenarios under %s: %w", dir, err)
	}

	return out, nil
}

func (s *Scenario) validate() error {
	var errs []error

	if !idPattern.MatchString(s.ID) {
		errs = append(errs, fmt.Errorf("id %q must look like area.name, in lower case", s.ID))
	}

	if s.Title == "" {
		errs = append(errs, errors.New("title is empty"))
	}

	if len(s.Covers) == 0 {
		errs = append(errs, errors.New("covers lists no inventory elements"))
	}

	if _, ok := topologies[s.Topology]; !ok {
		errs = append(errs, fmt.Errorf("topology %q is unknown; use one of %s", s.Topology, strings.Join(topologyNames(), ", ")))
	}

	if s.Duration.Duration == 0 {
		errs = append(errs, errors.New("duration is not set"))
	}

	faultIDs, faultErrs := s.validateFaults()
	errs = append(errs, faultErrs...)
	errs = append(errs, s.validateWorkloads()...)
	errs = append(errs, s.validateSteps(faultIDs)...)
	errs = append(errs, s.parseInvariants()...)

	return errors.Join(errs...)
}

// validateFaults checks the fault library entries and returns their IDs.
func (s *Scenario) validateFaults() (map[string]bool, []error) {
	var errs []error

	faultIDs := map[string]bool{}

	for _, f := range s.Faults {
		if f.ID == "" {
			errs = append(errs, fmt.Errorf("a fault of type %q has no id", f.Type))
		}

		if _, ok := faultTypes[f.Type]; !ok {
			errs = append(errs, fmt.Errorf("fault %q: type %q is not in the fault library", f.ID, f.Type))
		}

		faultIDs[f.ID] = true
	}

	for _, id := range s.Setup.Faults {
		if !faultIDs[id] {
			errs = append(errs, fmt.Errorf("setup.faults: no fault with id %q", id))
		}
	}

	return faultIDs, errs
}

func (s *Scenario) validateWorkloads() []error {
	var errs []error

	for _, w := range s.Setup.Workloads {
		if !slices.Contains(workloadNames, w.Name) {
			errs = append(errs, fmt.Errorf("workload %q is unknown; use one of %s", w.Name, strings.Join(workloadNames, ", ")))
		}
	}

	return errs
}

func (s *Scenario) validateSteps(faultIDs map[string]bool) []error {
	var errs []error

	for i, st := range slices.Concat(s.Steps, s.Success) {
		if _, ok := stepActions[st.Do]; !ok {
			errs = append(errs, fmt.Errorf("step %d (%s): action %q is unknown", i+1, st.Title(), st.Do))
		}

		if (st.Do == "inject" || st.Do == "revert" || st.Do == "expect-fault-hits") && !faultIDs[st.Fault] {
			errs = append(errs, fmt.Errorf("step %d: no fault with id %q", i+1, st.Fault))
		}

		if st.Expect != "" && st.Expect != "success" && st.Expect != "failure" {
			errs = append(errs, fmt.Errorf("step %d: expect must be success or failure, not %q", i+1, st.Expect))
		}
	}

	return errs
}

func (s *Scenario) parseInvariants() []error {
	var errs []error

	for _, text := range s.allInvariants() {
		inv, err := parseInvariant(text)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		s.invariants = append(s.invariants, inv)
	}

	return errs
}

// defaultInvariants hold for every scenario, as the catalog requires.
var defaultInvariants = []string{
	"nodes.untouched-no-reboot",
	"nodes.no-reboot-loop",
	"workloads.no-data-loss",
	"logs.no-panics",
}

func (s *Scenario) allInvariants() []string {
	out := slices.Clone(s.Invariants)

	for _, d := range defaultInvariants {
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}

	return out
}

// Topology is a cluster shape from the scenario catalog.
type Topology struct {
	ControlPlanes, Workers int
}

var topologies = map[string]Topology{
	"single":    {1, 0},
	"ha-3cp":    {3, 0},
	"ha-3cp-1w": {3, 1},
	"ha-3cp-3w": {3, 3},
}

func topologyNames() []string {
	names := make([]string, 0, len(topologies))
	for n := range topologies {
		names = append(names, n)
	}

	slices.Sort(names)

	return names
}
