// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package collector

import (
	"fmt"
	"regexp"
)

// ignoredDisks are partitions, and devices without a disk behind them.
var ignoredDisks = regexp.MustCompile(`^(z?ram|loop|fd|(h|s|v|xv)d[a-z]|nvme\d+n\d+p)\d+$`)

func (c *Collector) collectDisks(e emitter) error {
	disks, err := c.block.ProcDiskstats()
	if err != nil {
		return fmt.Errorf("reading the disk statistics: %w", err)
	}

	const (
		sector      = 512 // the unit of the kernel, whatever the sector size of the disk is
		millisecond = 1.0 / 1000
		fixedFields = 3 // major, minor and name
	)

	for _, disk := range disks {
		if ignoredDisks.MatchString(disk.DeviceName) {
			continue
		}

		for i, m := range []struct {
			send  func(name, help string, value float64, labels ...string)
			name  string
			help  string
			value float64
		}{
			{e.counter, "reads_completed_total", "Reads completed.", float64(disk.ReadIOs)},
			{e.counter, "reads_merged_total", "Reads merged.", float64(disk.ReadMerges)},
			{e.counter, "read_bytes_total", "Bytes read.", float64(disk.ReadSectors) * sector},
			{e.counter, "read_time_seconds_total", "Time spent by all reads.", float64(disk.ReadTicks) * millisecond},
			{e.counter, "writes_completed_total", "Writes completed.", float64(disk.WriteIOs)},
			{e.counter, "writes_merged_total", "Writes merged.", float64(disk.WriteMerges)},
			{e.counter, "written_bytes_total", "Bytes written.", float64(disk.WriteSectors) * sector},
			{e.counter, "write_time_seconds_total", "Time spent by all writes.", float64(disk.WriteTicks) * millisecond},
			{e.gauge, "io_now", "Requests in progress.", float64(disk.IOsInProgress)},
			{e.counter, "io_time_seconds_total", "Time in which the disk had requests.", float64(disk.IOsTotalTicks) * millisecond},
			{e.counter, "io_time_weighted_seconds_total", "Time spent by all requests.", float64(disk.WeightedIOTicks) * millisecond},
			{e.counter, "discards_completed_total", "Discards completed.", float64(disk.DiscardIOs)},
			{e.counter, "discards_merged_total", "Discards merged.", float64(disk.DiscardMerges)},
			{e.counter, "discarded_sectors_total", "Sectors discarded.", float64(disk.DiscardSectors)},
			{e.counter, "discard_time_seconds_total", "Time spent by all discards.", float64(disk.DiscardTicks) * millisecond},
			{e.counter, "flush_requests_total", "Flushes completed.", float64(disk.FlushRequestsCompleted)},
			{e.counter, "flush_requests_time_seconds_total", "Time spent by all flushes.", float64(disk.TimeSpentFlushing) * millisecond},
		} {
			// the fields that this kernel does not have
			if i >= disk.IoStatsCount-fixedFields {
				break
			}

			m.send("disk_"+m.name, m.help, m.value, "device", disk.DeviceName)
		}
	}

	return nil
}
