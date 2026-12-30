// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package collector reads the operating system metrics of the node.
//
// The names, labels, types and units are those of node-exporter, so that the dashboards and alerts
// written for it keep working. testdata/node_exporter.prom holds what node-exporter reports for the
// files in testdata, and the tests compare it with the output of this package.
package collector

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/procfs"
	"github.com/prometheus/procfs/blockdevice"
	"github.com/prometheus/procfs/sysfs"
	"go.uber.org/zap"
)

const namespace = "node_"

// Collector is a prometheus.Collector for the metrics of the node.
//
// A source that fails is logged and reported in node_scrape_collector_success. It does not
// affect the other sources.
type Collector struct {
	logger  *zap.Logger
	sources []source

	procPath string
	sysPath  string

	proc  procfs.FS
	sys   sysfs.FS
	block blockdevice.FS

	cpuMu    sync.Mutex
	cpuTimes map[int64]cpuTimes
}

type source struct {
	name    string
	collect func(emitter) error
}

// New creates a Collector that reads the given mounts of procfs and sysfs.
func New(procPath, sysPath string, logger *zap.Logger) (*Collector, error) {
	proc, err := procfs.NewFS(procPath)
	if err != nil {
		return nil, fmt.Errorf("opening procfs: %w", err)
	}

	sys, err := sysfs.NewFS(sysPath)
	if err != nil {
		return nil, fmt.Errorf("opening sysfs: %w", err)
	}

	block, err := blockdevice.NewFS(procPath, sysPath)
	if err != nil {
		return nil, fmt.Errorf("opening block devices: %w", err)
	}

	c := &Collector{
		logger:   logger,
		procPath: procPath,
		sysPath:  sysPath,
		proc:     proc,
		sys:      sys,
		block:    block,
		cpuTimes: map[int64]cpuTimes{},
	}

	c.sources = []source{
		{"conntrack", c.collectConntrack},
		{"cpu", c.collectCPU},
		{"diskstats", c.collectDisks},
		{"filefd", c.collectFileDescriptors},
		{"loadavg", c.collectLoad},
		{"meminfo", c.collectMemory},
		{"netclass", c.collectInterfaces},
		{"netdev", c.collectTraffic},
		{"netstat", c.collectProtocols},
		{"pressure", c.collectPressure},
		{"sockstat", c.collectSockets},
		{"stat", c.collectKernel},
		{"time", collectTime},
		{"timex", collectClock},
		{"uname", collectUname},
		{"vmstat", c.collectVM},
	}

	return c, nil
}

// Describe implements prometheus.Collector.
//
// It sends nothing, because the metrics depend on the kernel and the hardware. The registry then
// checks them on every scrape.
func (c *Collector) Describe(chan<- *prometheus.Desc) {}

// Collect implements prometheus.Collector.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	e := emitter{ch}

	for _, s := range c.sources {
		start := time.Now()
		success := 1.0

		if err := s.collect(e); err != nil {
			c.logger.Warn("failed to collect metrics", zap.String("collector", s.name), zap.Error(err))

			success = 0
		}

		e.gauge("scrape_collector_duration_seconds", "Time the collector took.", time.Since(start).Seconds(), "collector", s.name)
		e.gauge("scrape_collector_success", "Whether the collector succeeded.", success, "collector", s.name)
	}
}

func (c *Collector) procFile(name string) string {
	return filepath.Join(c.procPath, name)
}

// emitter sends metrics. The labels alternate between names and values.
type emitter struct {
	ch chan<- prometheus.Metric
}

func (e emitter) counter(name, help string, value float64, labels ...string) {
	e.send(prometheus.CounterValue, name, help, value, labels)
}

func (e emitter) gauge(name, help string, value float64, labels ...string) {
	e.send(prometheus.GaugeValue, name, help, value, labels)
}

func (e emitter) untyped(name, help string, value float64, labels ...string) {
	e.send(prometheus.UntypedValue, name, help, value, labels)
}

func (e emitter) send(valueType prometheus.ValueType, name, help string, value float64, labels []string) {
	names := make([]string, 0, len(labels)/2)
	values := make([]string, 0, len(labels)/2)

	for i := 0; i+1 < len(labels); i += 2 {
		names = append(names, labels[i])
		// a label that is not UTF-8, such as an interface alias, would fail the whole scrape
		values = append(values, strings.ToValidUTF8(labels[i+1], "\uFFFD"))
	}

	desc := prometheus.NewDesc(namespace+name, help, names, nil)

	metric, err := prometheus.NewConstMetric(desc, valueType, value, values...)
	if err != nil {
		metric = prometheus.NewInvalidMetric(desc, err)
	}

	e.ch <- metric
}
