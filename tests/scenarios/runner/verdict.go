// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// Verdict is the result of one run of one scenario.
type Verdict struct {
	Scenario  *Scenario `json:"-"`
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Covers    []string  `json:"covers"`
	RunID     string    `json:"run_id"`
	Namespace string    `json:"namespace"`
	// Verdict is pass, fail or blocked. Blocked means the run could not test
	// the product, for example because a tool was missing on the runner.
	Verdict    string                  `json:"verdict"`
	Reasons    []string                `json:"reasons,omitempty"`
	Version    string                  `json:"version,omitempty"`
	Cluster    string                  `json:"cluster,omitempty"`
	Started    time.Time               `json:"started"`
	Finished   time.Time               `json:"finished"`
	Seconds    float64                 `json:"seconds"`
	Steps      []StepResult            `json:"steps"`
	Success    []StepResult            `json:"success"`
	Invariants []CheckResult           `json:"invariants"`
	Probes     map[string]ProbeStats   `json:"probes,omitempty"`
	Outages    map[string][]window     `json:"expected_outages,omitempty"`
	Counter    *CounterTracker         `json:"counter,omitempty"`
	Writer     *WriterReport           `json:"etcd_writer,omitempty"`
	Boots      map[string][]bootRecord `json:"boots,omitempty"`
	Timeline   []Event                 `json:"timeline,omitempty"`
	// Concurrent lists what other actors did to the cluster during the run.
	Concurrent []Event `json:"concurrent_activity,omitempty"`
	failed     bool
	blocked    bool
}

func (v *Verdict) fail(reason string) {
	v.failed = true
	v.Reasons = append(v.Reasons, reason)
}

func (v *Verdict) block(err error) {
	v.blocked = true
	v.Reasons = append(v.Reasons, "blocked: "+err.Error())
}

func (v *Verdict) finish(r *Run) {
	v.ID, v.Title, v.Covers = r.sc.ID, r.sc.Title, r.sc.Covers
	v.Finished = time.Now()
	v.Seconds = v.Finished.Sub(v.Started).Seconds()

	switch {
	case v.blocked && !v.failed:
		v.Verdict = "blocked"
	case v.failed || v.blocked:
		v.Verdict = "fail"
	default:
		v.Verdict = "pass"
	}

	v.Probes = map[string]ProbeStats{}

	for name, p := range r.probes {
		v.Probes[name] = p.stats(r.outageWindows(name))
	}

	r.mu.Lock()
	v.Outages = r.outages
	v.Timeline = append([]Event(nil), r.events...)
	v.Concurrent = append([]Event(nil), r.foreignLog...)
	r.mu.Unlock()

	v.Counter = r.counter
	v.Writer = r.writerReport

	if r.boots != nil {
		r.boots.mu.Lock()
		v.Boots = r.boots.boots
		r.boots.mu.Unlock()
	}
}

// Report is a test report in the format of heimdallos.github.io/reports/schema.json, version 1.
type Report struct {
	Schema     int              `json:"schema"`
	ID         string           `json:"id"`
	Title      string           `json:"title,omitempty"`
	Version    string           `json:"version"`
	Repository string           `json:"repository,omitempty"`
	Commit     string           `json:"commit"`
	Date       string           `json:"date"`
	Runs       []string         `json:"runs,omitempty"`
	Notes      string           `json:"notes,omitempty"`
	Suites     []any            `json:"suites"`
	Scenarios  []ReportScenario `json:"scenarios"`
	Coverage   ReportCoverage   `json:"coverage"`
}

// ReportScenario is one scenario entry of a report.
type ReportScenario struct {
	Name      string  `json:"name"`
	Verdict   string  `json:"verdict"`
	Recording *string `json:"recording"`
	Link      *string `json:"link"`
	Notes     string  `json:"notes,omitempty"`
}

// ReportCoverage is the coverage entry of a report. Percent is the share of
// the feature inventory verified live; the two extra fields tell it apart
// from the share that unit and integration tests exercise.
type ReportCoverage struct {
	Percent        *float64      `json:"percent"`
	Link           *string       `json:"link"`
	VerifiedLive   *CoverageAxis `json:"verified_live,omitempty"`
	CoveredByTests *CoverageAxis `json:"covered_by_tests,omitempty"`
}

// CoverageAxis is one way of counting covered inventory elements.
type CoverageAxis struct {
	Percent *float64 `json:"percent"`
	Covered int      `json:"covered"`
	Total   int      `json:"total"`
	Notes   string   `json:"notes,omitempty"`
}

var reportID = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// reportScenario turns a verdict into the entry the site shows.
func (v *Verdict) reportScenario(runURL string) ReportScenario {
	s := ReportScenario{Name: v.ID + ": " + v.Title}

	switch v.Verdict {
	case "pass":
		s.Verdict = "pass"
	case "fail":
		s.Verdict = "fail"
	default:
		s.Verdict = "not-run"
	}

	if runURL != "" {
		s.Link = &runURL
	}

	var notes []string

	if v.Cluster != "" {
		notes = append(notes, "Cluster: "+v.Cluster+".")
	}

	if v.Version != "" {
		notes = append(notes, "HeimdallOS "+v.Version+".")
	}

	notes = append(notes, fmt.Sprintf("Took %s.", time.Duration(v.Seconds*float64(time.Second)).Round(time.Minute)))

	if len(v.Reasons) > 0 {
		notes = append(notes, strings.Join(v.Reasons, " "))
	}

	if len(v.Concurrent) > 0 {
		notes = append(notes, fmt.Sprintf("Other actors acted on the cluster %d times during the run; see concurrent_activity in the details.", len(v.Concurrent)))
	}

	s.Notes = strings.Join(notes, " ")

	return s
}

// write saves the verdict as details.json and as a one-scenario report, verdict.json.
func (v *Verdict) write(dir string, opts Options) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating the verdict directory: %w", err)
	}

	if err := writeJSON(filepath.Join(dir, "details.json"), v); err != nil {
		return err
	}

	date := v.Finished.UTC()
	version := v.Version

	if version == "" {
		version = "main"
	}

	rep := Report{
		Schema:     1,
		ID:         reportID.ReplaceAllString(fmt.Sprintf("%s-scenario-%s-%s", date.Format("2006-01-02"), v.ID, shortSHA(opts.Commit)), "-"),
		Title:      "Scenario " + v.ID,
		Version:    version,
		Repository: opts.Repository,
		Commit:     opts.Commit,
		Date:       date.Format(time.RFC3339),
		Suites:     []any{},
		Scenarios:  []ReportScenario{v.reportScenario(opts.RunURL)},
		Coverage:   ReportCoverage{},
	}

	if opts.RunURL != "" {
		rep.Runs = []string{runOf(opts.RunURL)}
	}

	return writeJSON(filepath.Join(dir, "verdict.json"), rep)
}

func shortSHA(s string) string {
	if len(s) > 8 {
		return s[:8]
	}

	return s
}

// runOf trims a job URL to the URL of its workflow run.
func runOf(url string) string {
	if i := strings.Index(url, "/job/"); i > 0 {
		return url[:i]
	}

	return url
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding %s: %w", path, err)
	}

	if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}

	return nil
}

// Merge combines one-scenario reports into one report, and computes the
// share of the inventory that passing scenarios verified on live clusters.
func Merge(inputs []string, inventoryPath, out, title string) error {
	var (
		merged  Report
		passing []string
	)

	for _, in := range inputs {
		rep, err := readReport(in)
		if err != nil {
			return err
		}

		if merged.Schema == 0 {
			merged = rep
			merged.Scenarios = nil
			merged.Runs = nil
		}

		merged.Scenarios = append(merged.Scenarios, rep.Scenarios...)

		for _, run := range rep.Runs {
			if !slices.Contains(merged.Runs, run) {
				merged.Runs = append(merged.Runs, run)
			}
		}

		passing = append(passing, passingCovers(in)...)
	}

	if merged.Schema == 0 {
		return errors.New("no reports to merge")
	}

	sort.Slice(merged.Scenarios, func(i, j int) bool { return merged.Scenarios[i].Name < merged.Scenarios[j].Name })

	date, err := time.Parse(time.RFC3339, merged.Date)
	if err != nil {
		return fmt.Errorf("report date %q: %w", merged.Date, err)
	}

	merged.ID = reportID.ReplaceAllString(fmt.Sprintf("%s-scenarios-%s", date.Format("2006-01-02"), shortSHA(merged.Commit)), "-")
	merged.Title = title
	merged.Notes = "Scenario tests on QEMU clusters on the HeimdallOS CI runners. Coverage is the share of the feature inventory " +
		"that passing scenarios exercised on a live cluster (verified_live); covered_by_tests is not measured by this report."

	if inventoryPath != "" {
		live, err := liveCoverage(inventoryPath, passing)
		if err != nil {
			return err
		}

		merged.Coverage = ReportCoverage{Percent: live.Percent, VerifiedLive: live}
	}

	return writeJSON(out, merged)
}

func readReport(path string) (Report, error) {
	var rep Report

	raw, err := os.ReadFile(path)
	if err != nil {
		return rep, fmt.Errorf("reading report: %w", err)
	}

	if err := json.Unmarshal(raw, &rep); err != nil {
		return rep, fmt.Errorf("%s is not a report: %w", path, err)
	}

	return rep, nil
}

// passingCovers returns the inventory elements a scenario covers when it
// passed; the details next to its report list them.
func passingCovers(reportPath string) []string {
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(reportPath), "details.json"))
	if err != nil {
		return nil
	}

	var d struct {
		Verdict string   `json:"verdict"`
		Covers  []string `json:"covers"`
	}

	if json.Unmarshal(raw, &d) != nil || d.Verdict != "pass" {
		return nil
	}

	return d.Covers
}

// liveCoverage counts the inventory elements that the covers: patterns of
// passing scenarios match, with the matching rules of tests/inventory.
func liveCoverage(inventoryPath string, patterns []string) (*CoverageAxis, error) {
	raw, err := os.ReadFile(inventoryPath)
	if err != nil {
		return nil, fmt.Errorf("cannot read the inventory: %w", err)
	}

	var inv struct {
		Categories map[string][]struct {
			ID string `yaml:"id"`
		} `yaml:"categories"`
	}

	if err := yaml.Unmarshal(raw, &inv); err != nil {
		return nil, fmt.Errorf("cannot parse the inventory: %w", err)
	}

	res := make([]*regexp.Regexp, 0, len(patterns))

	for _, p := range patterns {
		var b strings.Builder

		b.WriteString("^")

		for _, ch := range p {
			switch ch {
			case '*':
				b.WriteString(".*")
			case '?':
				b.WriteString(".")
			default:
				b.WriteString(regexp.QuoteMeta(string(ch)))
			}
		}

		b.WriteString("$")
		res = append(res, regexp.MustCompile(b.String()))
	}

	axis := &CoverageAxis{Notes: "inventory elements named in covers: of scenarios that passed on a live cluster"}

	for _, items := range inv.Categories {
		for _, it := range items {
			axis.Total++

			for _, re := range res {
				if re.MatchString(it.ID) {
					axis.Covered++

					break
				}
			}
		}
	}

	if axis.Total > 0 {
		p := float64(int(10000*float64(axis.Covered)/float64(axis.Total))) / 100
		axis.Percent = &p
	}

	return axis, nil
}

func parsePrefix(cidr string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(cidr)
	if err != nil {
		return p, fmt.Errorf("cannot parse the network %q: %w", cidr, err)
	}

	return p.Masked(), nil
}
