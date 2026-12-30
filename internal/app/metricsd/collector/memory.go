// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package collector

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func (c *Collector) collectMemory(e emitter) error {
	// Active(anon) becomes Active_anon
	name := strings.NewReplacer("(", "_", ")", "", ":", "")

	return eachLine(c.procFile("meminfo"), func(fields []string) error {
		value, err := fieldValue(fields)
		if err != nil {
			return err
		}

		key := "memory_" + name.Replace(fields[0])

		if len(fields) == 3 { // the unit, always kB
			key += "_bytes"
			value *= 1024
		}

		e.gauge(key, "Field "+strings.TrimSuffix(fields[0], ":")+" of /proc/meminfo.", value)

		return nil
	})
}

// vmFields are the fields of /proc/vmstat that node-exporter reports by default.
var vmFields = regexp.MustCompile(`^(oom_kill|pgpg|pswp|pg.*fault)`)

func (c *Collector) collectVM(e emitter) error {
	return eachLine(c.procFile("vmstat"), func(fields []string) error {
		if !vmFields.MatchString(fields[0]) {
			return nil
		}

		value, err := fieldValue(fields)
		if err != nil {
			return err
		}

		e.untyped("vmstat_"+fields[0], "Field "+fields[0]+" of /proc/vmstat.", value)

		return nil
	})
}

func (c *Collector) collectPressure(e emitter) error {
	for _, resource := range []string{"cpu", "io", "memory", "irq"} {
		stats, err := c.proc.PSIStatsForResource(resource)

		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, unix.EOPNOTSUPP): // not built into the kernel, or switched off
			continue
		case err != nil:
			return err
		}

		const microseconds = 1e6

		if stats.Some != nil {
			e.counter("pressure_"+resource+"_waiting_seconds_total", "Time in which at least one process waited for the resource.", float64(stats.Some.Total)/microseconds)
		}

		// the kernel reports zeros for the whole system when all processes wait for a CPU
		if stats.Full != nil && resource != "cpu" {
			e.counter("pressure_"+resource+"_stalled_seconds_total", "Time in which all processes waited for the resource.", float64(stats.Full.Total)/microseconds)
		}
	}

	return nil
}

// eachLine calls f with the fields of every line of the file that is not empty.
func eachLine(path string, f func(fields []string) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}

	defer file.Close() //nolint:errcheck

	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}

		if err = f(fields); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}

	return scanner.Err()
}

// fieldValue returns the number in the second field.
func fieldValue(fields []string) (float64, error) {
	if len(fields) < 2 {
		return 0, fmt.Errorf("no value for %q", fields[0])
	}

	return strconv.ParseFloat(fields[1], 64)
}
