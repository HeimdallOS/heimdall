// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package collector

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"

	"github.com/prometheus/procfs"
)

// cpuModes are the modes in the order of cpuTimes.
var cpuModes = [...]string{"user", "nice", "system", "idle", "iowait", "irq", "softirq", "steal"}

// cpuTimes are the times of a CPU by mode, followed by its guest and guest nice time.
type cpuTimes [len(cpuModes) + 2]float64

const (
	idleMode = 3

	// hotplugJump is how far the idle time goes back when a CPU was replugged and starts from zero.
	hotplugJump = 3.0
)

func (c *Collector) collectCPU(e emitter) error {
	stat, err := c.proc.Stat()
	if err != nil {
		return fmt.Errorf("reading the kernel statistics: %w", err)
	}

	for cpu, times := range c.monotonicCPUTimes(stat.CPU) {
		number := strconv.FormatInt(cpu, 10)

		for i, mode := range cpuModes {
			e.counter("cpu_seconds_total", "Time the CPU spent in each mode.", times[i], "cpu", number, "mode", mode)
		}

		for i, mode := range []string{"user", "nice"} {
			e.counter("cpu_guest_seconds_total", "Time the CPU spent in guests, by mode.", times[len(cpuModes)+i], "cpu", number, "mode", mode)
		}
	}

	return c.collectOnlineCPUs(e)
}

// monotonicCPUTimes keeps the times from going back.
//
// The kernel sometimes reports slightly less idle or iowait time than before. Prometheus would take
// that for a restart of the counter and compute a huge rate.
func (c *Collector) monotonicCPUTimes(stats map[int64]procfs.CPUStat) map[int64]cpuTimes {
	c.cpuMu.Lock()
	defer c.cpuMu.Unlock()

	result := make(map[int64]cpuTimes, len(stats))

	for cpu, s := range stats {
		times := cpuTimes{s.User, s.Nice, s.System, s.Idle, s.Iowait, s.IRQ, s.SoftIRQ, s.Steal, s.Guest, s.GuestNice}

		if last, ok := c.cpuTimes[cpu]; ok && last[idleMode]-times[idleMode] < hotplugJump {
			for i := range times {
				times[i] = max(times[i], last[i])
			}
		}

		result[cpu] = times
	}

	c.cpuTimes = result

	return result
}

func (c *Collector) collectOnlineCPUs(e emitter) error {
	cpus, err := c.sys.CPUs()
	if err != nil {
		return fmt.Errorf("listing the CPUs: %w", err)
	}

	for _, cpu := range cpus {
		online, err := cpu.Online()

		switch {
		case errors.Is(err, fs.ErrNotExist): // the CPU can't be switched off
			continue
		case err != nil:
			return fmt.Errorf("reading the state of CPU %s: %w", cpu.Number(), err)
		}

		value := 0.0
		if online {
			value = 1
		}

		e.gauge("cpu_online", "Whether the CPU is online.", value, "cpu", cpu.Number())
	}

	return nil
}

func (c *Collector) collectLoad(e emitter) error {
	load, err := c.proc.LoadAvg()
	if err != nil {
		return fmt.Errorf("reading the load average: %w", err)
	}

	e.gauge("load1", "Load average over 1 minute.", load.Load1)
	e.gauge("load5", "Load average over 5 minutes.", load.Load5)
	e.gauge("load15", "Load average over 15 minutes.", load.Load15)

	return nil
}

func (c *Collector) collectKernel(e emitter) error {
	stat, err := c.proc.Stat()
	if err != nil {
		return fmt.Errorf("reading the kernel statistics: %w", err)
	}

	e.gauge("boot_time_seconds", "Time when the node booted, in Unix time.", float64(stat.BootTime))
	e.counter("context_switches_total", "Number of context switches.", float64(stat.ContextSwitches))
	e.counter("forks_total", "Number of processes created.", float64(stat.ProcessCreated))
	e.counter("intr_total", "Number of interrupts served.", float64(stat.IRQTotal))
	e.gauge("procs_blocked", "Number of processes that wait for I/O.", float64(stat.ProcessesBlocked))
	e.gauge("procs_running", "Number of processes that can run.", float64(stat.ProcessesRunning))

	return nil
}
