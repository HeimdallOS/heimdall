// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Command inventory reports which elements of the feature inventory are covered
// by test scenarios.
//
// It reads tests/inventory/inventory.yaml and every scenario file
// tests/scenarios/**/*.yaml. A scenario lists the inventory IDs it exercises in
// its covers: field; an entry may use * (any sequence of characters, dots
// included) and ? (any one character), for example config.v1alpha1.machine.network.*.
// Run it from the repository root with "make inventory-coverage".
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"
)

// inventory is the part of inventory.yaml the report needs.
type inventory struct {
	Categories map[string][]struct {
		ID string `yaml:"id"`
	} `yaml:"categories"`
}

// scenario is the part of a scenario file the report needs.
type scenario struct {
	Covers []string `yaml:"covers"`
}

// pattern is one covers: entry of a scenario.
type pattern struct {
	text string
	file string
	re   *regexp.Regexp
}

// CategoryReport is the coverage of one inventory category.
type CategoryReport struct {
	Category  string   `json:"category"`
	Covered   int      `json:"covered"`
	Total     int      `json:"total"`
	Uncovered []string `json:"uncovered"`
}

// UnmatchedPattern is a covers: entry that matches no inventory ID, usually a typo
// or an element that was renamed or removed.
type UnmatchedPattern struct {
	Pattern string `json:"pattern"`
	File    string `json:"file"`
}

// Report is the whole coverage report.
type Report struct {
	Scenarios  int                `json:"scenarios"`
	Covered    int                `json:"covered"`
	Total      int                `json:"total"`
	Categories []CategoryReport   `json:"categories"`
	Unmatched  []UnmatchedPattern `json:"unmatched,omitempty"`
}

func main() {
	inventoryPath := flag.String("inventory", "tests/inventory/inventory.yaml", "inventory file")
	scenariosDir := flag.String("scenarios", "tests/scenarios", "directory with scenario files")
	format := flag.String("format", "markdown", "output format: markdown or json")

	flag.Parse()

	if *format != "markdown" && *format != "json" {
		log.Fatalf("unknown format %q; use markdown or json", *format)
	}

	inv, err := readInventory(*inventoryPath)
	if err != nil {
		log.Fatal(err)
	}

	patterns, scenarios, err := readScenarios(*scenariosDir)
	if err != nil {
		log.Fatal(err)
	}

	report := buildReport(inv, patterns, scenarios)

	if *format == "json" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(report)
	} else {
		err = writeMarkdown(os.Stdout, report)
	}

	if err != nil {
		log.Fatalf("cannot write the report: %v", err)
	}
}

func readInventory(path string) (inventory, error) {
	var inv inventory

	raw, err := os.ReadFile(path)
	if err != nil {
		return inv, fmt.Errorf("cannot read the inventory; run \"make inventory\" to generate it: %w", err)
	}

	if err := yaml.Unmarshal(raw, &inv); err != nil {
		return inv, fmt.Errorf("cannot parse the inventory %q: %w", path, err)
	}

	return inv, nil
}

// readScenarios reads the covers: entries of every scenario file under dir. A
// missing directory means there are no scenarios yet.
func readScenarios(dir string) (patterns []pattern, scenarios int, err error) {
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && path == dir {
				return filepath.SkipDir
			}

			return err
		}

		if d.IsDir() || (filepath.Ext(path) != ".yaml" && filepath.Ext(path) != ".yml") {
			return nil
		}

		covers, err := readScenarioCovers(path)
		if err != nil {
			return err
		}

		scenarios++

		for _, text := range covers {
			patterns = append(patterns, pattern{text: text, file: filepath.ToSlash(path), re: compilePattern(text)})
		}

		return nil
	})
	if err != nil {
		return nil, 0, fmt.Errorf("reading the scenarios in %q: %w", dir, err)
	}

	return patterns, scenarios, nil
}

// readScenarioCovers returns the covers: entries of one scenario file.
func readScenarioCovers(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading the scenario %q: %w", path, err)
	}

	var s scenario

	if err := yaml.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("cannot parse the scenario %q: %w", path, err)
	}

	return s.Covers, nil
}

// compilePattern turns a covers: entry into a regular expression that matches
// whole IDs. Only * and ? are special; brackets and dots are literal, because
// IDs contain them (machine.network.interfaces[].mtu).
func compilePattern(text string) *regexp.Regexp {
	var b strings.Builder

	b.WriteString("^")

	for _, r := range text {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}

	b.WriteString("$")

	return regexp.MustCompile(b.String())
}

func buildReport(inv inventory, patterns []pattern, scenarios int) Report {
	report := Report{Scenarios: scenarios}
	matched := make([]bool, len(patterns))

	categories := make([]string, 0, len(inv.Categories))
	for c := range inv.Categories {
		categories = append(categories, c)
	}

	sort.Strings(categories)

	for _, category := range categories {
		cr := CategoryReport{Category: category, Uncovered: []string{}}

		for _, item := range inv.Categories[category] {
			cr.Total++

			covered := false

			for i, p := range patterns {
				if p.re.MatchString(item.ID) {
					covered = true
					matched[i] = true
				}
			}

			if covered {
				cr.Covered++
			} else {
				cr.Uncovered = append(cr.Uncovered, item.ID)
			}
		}

		report.Covered += cr.Covered
		report.Total += cr.Total
		report.Categories = append(report.Categories, cr)
	}

	for i, p := range patterns {
		if !matched[i] {
			report.Unmatched = append(report.Unmatched, UnmatchedPattern{Pattern: p.text, File: p.file})
		}
	}

	return report
}

func percent(covered, total int) string {
	if total == 0 {
		return "n/a"
	}

	return fmt.Sprintf("%.1f%%", float64(covered)*100/float64(total))
}

func writeMarkdown(w io.Writer, r Report) error {
	var b strings.Builder

	fmt.Fprintf(&b, "## Feature inventory coverage\n\n")
	fmt.Fprintf(&b, "%d scenarios cover %d of %d inventory elements (%s).\n\n", r.Scenarios, r.Covered, r.Total, percent(r.Covered, r.Total))
	fmt.Fprintf(&b, "| Category | Covered | Total | Coverage |\n|---|---:|---:|---:|\n")

	for _, c := range r.Categories {
		fmt.Fprintf(&b, "| %s | %d | %d | %s |\n", c.Category, c.Covered, c.Total, percent(c.Covered, c.Total))
	}

	if len(r.Unmatched) > 0 {
		fmt.Fprintf(&b, "\n### Entries that match no element\n\n")

		for _, u := range r.Unmatched {
			fmt.Fprintf(&b, "- `%s` in %s\n", u.Pattern, u.File)
		}
	}

	fmt.Fprintf(&b, "\n### Uncovered elements\n")

	for _, c := range r.Categories {
		if len(c.Uncovered) == 0 {
			continue
		}

		fmt.Fprintf(&b, "\n<details><summary>%s: %d uncovered</summary>\n\n", c.Category, len(c.Uncovered))

		for _, id := range c.Uncovered {
			fmt.Fprintf(&b, "- `%s`\n", id)
		}

		fmt.Fprintf(&b, "\n</details>\n")
	}

	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("writing the coverage report: %w", err)
	}

	return nil
}
