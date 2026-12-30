// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package collector_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"

	"github.com/siderolabs/talos/internal/app/metricsd/collector"
)

// notServed are the metrics of node-exporter that the node does not serve.
var notServed = []string{
	"node_disk_info",           // needs the udev database
	"node_exporter_build_info", // it is not node-exporter
	"node_timex_pps_",          // needs a clock with a pulse per second signal
}

// live are the metrics that come from system calls and not from the files in testdata.
var live = []string{
	"node_scrape_collector_duration_seconds",
	"node_time_",
	"node_timex_",
	"node_uname_info",
}

// newFields are the fields of /proc/meminfo that this version of node-exporter does not know yet.
var newFields = []string{
	"node_memory_Balloon_bytes",
	"node_memory_FileHugePages_bytes",
	"node_memory_FilePmdMapped_bytes",
	"node_memory_GPUActive_bytes",
	"node_memory_GPUReclaim_bytes",
	"node_memory_KReclaimable_bytes",
	"node_memory_SecPageTables_bytes",
}

func hasPrefix(name string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) })
}

func gather(t *testing.T, procPath, sysPath string) map[string]*dto.MetricFamily {
	t.Helper()

	c, err := collector.New(procPath, sysPath, zaptest.NewLogger(t))
	require.NoError(t, err)

	registry := prometheus.NewPedanticRegistry()
	require.NoError(t, registry.Register(c))

	families, err := registry.Gather()
	require.NoError(t, err)

	result := map[string]*dto.MetricFamily{}

	for _, family := range families {
		result[family.GetName()] = family
	}

	return result
}

// series returns the values by labels.
func series(family *dto.MetricFamily) map[string]float64 {
	result := map[string]float64{}

	for _, m := range family.GetMetric() {
		var labels []string

		for _, l := range m.GetLabel() {
			labels = append(labels, l.GetName()+"="+l.GetValue())
		}

		slices.Sort(labels)

		result[strings.Join(labels, ",")] = m.GetCounter().GetValue() + m.GetGauge().GetValue() + m.GetUntyped().GetValue()
	}

	return result
}

func labelNames(family *dto.MetricFamily) []string {
	labels := family.GetMetric()[0].GetLabel()
	names := make([]string, 0, len(labels))

	for _, l := range labels {
		names = append(names, l.GetName())
	}

	slices.Sort(names)

	return names
}

// TestSameAsNodeExporter compares the metrics with those node-exporter reports for the same files.
func TestSameAsNodeExporter(t *testing.T) {
	f, err := os.Open("testdata/node_exporter.prom")
	require.NoError(t, err)

	t.Cleanup(func() { f.Close() }) //nolint:errcheck

	parser := expfmt.NewTextParser(model.LegacyValidation)

	expected, err := parser.TextToMetricFamilies(f)
	require.NoError(t, err)

	actual := gather(t, "testdata/proc", "testdata/sys")

	for name, want := range expected {
		if hasPrefix(name, notServed) {
			assert.NotContains(t, actual, name)

			continue
		}

		if !assert.Contains(t, actual, name) {
			continue
		}

		got := actual[name]

		assert.Equal(t, want.GetType(), got.GetType(), name)

		if hasPrefix(name, live) {
			assert.Equal(t, labelNames(want), labelNames(got), name)

			continue
		}

		assert.InDeltaMapValues(t, series(want), series(got), 1e-6, name)
	}

	var additional []string

	for name := range actual {
		if _, ok := expected[name]; !ok {
			additional = append(additional, name)
		}
	}

	assert.ElementsMatch(t, newFields, additional)
}

// TestMissingFiles checks that a source that fails doesn't take the others with it.
func TestMissingFiles(t *testing.T) {
	proc := t.TempDir()

	load, err := os.ReadFile("testdata/proc/loadavg")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(proc, "loadavg"), load, 0o600))

	actual := gather(t, proc, "testdata/sys")

	assert.Contains(t, actual, "node_load1")
	assert.NotContains(t, actual, "node_memory_MemTotal_bytes")

	success := series(actual["node_scrape_collector_success"])

	assert.InDelta(t, 1, success["collector=loadavg"], 0)
	assert.InDelta(t, 0, success["collector=meminfo"], 0)

	// these are optional in the kernel
	assert.InDelta(t, 1, success["collector=pressure"], 0)
	assert.InDelta(t, 1, success["collector=conntrack"], 0)
}

// TestThisSystem reads the files of the system that runs the test.
func TestThisSystem(t *testing.T) {
	actual := gather(t, "/proc", "/sys")

	for name, value := range series(actual["node_scrape_collector_success"]) {
		assert.InDelta(t, 1, value, 0, name)
	}
}
