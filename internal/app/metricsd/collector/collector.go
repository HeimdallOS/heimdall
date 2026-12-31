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
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/procfs"
	"github.com/prometheus/procfs/blockdevice"
	"github.com/prometheus/procfs/sysfs"
	"go.uber.org/zap"
	"golang.org/x/sys/unix"
)

// Collector is a prometheus.Collector for the metrics of the node.
//
// A source that fails is reported in node_scrape_collector_success and does not affect the other
// sources. The log says when it starts and stops failing.
type Collector struct {
	logger  *zap.Logger
	sources []source

	procPath string

	proc  procfs.FS
	sys   sysfs.FS
	block blockdevice.FS

	cpuMu    sync.Mutex
	cpuTimes map[int64]cpuTimes

	statfs        func(path string, stat *unix.Statfs_t) error
	statfsTimeout time.Duration
	statfsMu      sync.Mutex
	statfsStuck   map[string]struct{}

	services ServiceLister
}

// Options are the sources of the metrics.
type Options struct {
	// ProcPath and SysPath are the mounts of procfs and sysfs.
	ProcPath string
	SysPath  string
	// Services lists the services of the node.
	Services ServiceLister
}

type source struct {
	name    string
	collect func(emitter) error
	// failing is set while the source fails, so that only changes are logged: a source can fail for
	// as long as the node runs, and a client decides how often it scrapes
	failing *atomic.Bool
}

// New creates a Collector.
func New(opts Options, logger *zap.Logger) (*Collector, error) {
	proc, err := procfs.NewFS(opts.ProcPath)
	if err != nil {
		return nil, fmt.Errorf("opening procfs: %w", err)
	}

	sys, err := sysfs.NewFS(opts.SysPath)
	if err != nil {
		return nil, fmt.Errorf("opening sysfs: %w", err)
	}

	block, err := blockdevice.NewFS(opts.ProcPath, opts.SysPath)
	if err != nil {
		return nil, fmt.Errorf("opening block devices: %w", err)
	}

	c := &Collector{
		logger:        logger,
		procPath:      opts.ProcPath,
		proc:          proc,
		sys:           sys,
		block:         block,
		cpuTimes:      map[int64]cpuTimes{},
		statfs:        unix.Statfs,
		statfsTimeout: statfsTimeout,
		statfsStuck:   map[string]struct{}{},
		services:      opts.Services,
	}

	for name, collect := range map[string]func(emitter) error{
		"conntrack":  c.collectConntrack,
		"cpu":        c.collectCPU,
		"diskstats":  c.collectDisks,
		"filefd":     c.collectFileDescriptors,
		"filesystem": c.collectFilesystems,
		"loadavg":    c.collectLoad,
		"meminfo":    c.collectMemory,
		"netclass":   c.collectInterfaces,
		"netdev":     c.collectTraffic,
		"netstat":    c.collectProtocols,
		"pressure":   c.collectPressure,
		"sockstat":   c.collectSockets,
		"stat":       c.collectKernel,
		"systemd":    c.collectServices,
		"time":       collectTime,
		"timex":      collectClock,
		"uname":      collectUname,
		"vmstat":     c.collectVM,
	} {
		c.sources = append(c.sources, source{name: name, collect: collect, failing: new(atomic.Bool)})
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
	e := emitter{ch: ch, namespace: "node_"}

	for _, s := range c.sources {
		start := time.Now()
		success := 1.0

		err := s.collect(e)
		if err != nil {
			success = 0
		}

		if wasFailing := s.failing.Swap(err != nil); err != nil && !wasFailing {
			c.logger.Warn("failed to collect metrics", zap.String("collector", s.name), zap.Error(err))
		} else if err == nil && wasFailing {
			c.logger.Info("collecting metrics again", zap.String("collector", s.name))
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
	ch        chan<- prometheus.Metric
	namespace string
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

	desc := prometheus.NewDesc(e.namespace+name, help, names, nil)

	metric, err := prometheus.NewConstMetric(desc, valueType, value, values...)
	if err != nil {
		metric = prometheus.NewInvalidMetric(desc, err)
	}

	e.ch <- metric
}
