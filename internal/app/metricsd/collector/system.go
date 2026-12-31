// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package collector

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

func (c *Collector) collectFileDescriptors(e emitter) error {
	return eachLine(c.procFile("sys/fs/file-nr"), func(fields []string) error {
		if len(fields) != 3 {
			return fmt.Errorf("%d fields instead of 3", len(fields))
		}

		allocated, err := parseNumber(fields[0])
		if err != nil {
			return err
		}

		maximum, err := parseNumber(fields[2])
		if err != nil {
			return err
		}

		e.gauge("filefd_allocated", "File descriptors in use.", allocated)
		e.gauge("filefd_maximum", "Maximum number of file descriptors.", maximum)

		return nil
	})
}

func collectUname(e emitter) error {
	var u unix.Utsname

	if err := unix.Uname(&u); err != nil {
		return fmt.Errorf("reading the kernel version: %w", err)
	}

	e.gauge("uname_info", "Kernel and host name of the node. The value is always 1.", 1,
		"sysname", unix.ByteSliceToString(u.Sysname[:]),
		"release", unix.ByteSliceToString(u.Release[:]),
		"version", unix.ByteSliceToString(u.Version[:]),
		"machine", unix.ByteSliceToString(u.Machine[:]),
		"nodename", unix.ByteSliceToString(u.Nodename[:]),
		"domainname", unix.ByteSliceToString(u.Domainname[:]),
	)

	return nil
}

func collectTime(e emitter) error {
	now := time.Now()
	zone, offset := now.Zone()

	e.gauge("time_seconds", "Time of the node, in Unix time.", float64(now.UnixNano())/1e9)
	e.gauge("time_zone_offset_seconds", "Offset of the time zone.", float64(offset), "time_zone", zone)

	return nil
}

// collectClock reports how well the clock is synchronized.
func collectClock(e emitter) error {
	var t unix.Timex // no modes, so it only reads

	state, err := unix.Adjtimex(&t)
	if err != nil {
		return fmt.Errorf("reading the state of the clock: %w", err)
	}

	const (
		micro      = 1e6
		nano       = 1e9
		scaledPPM  = 1e6 * (1 << 16) // parts per million with a 16 bit fraction
		clockError = 5               // TIME_ERROR
		statusNano = 0x2000          // STA_NANO
	)

	unit := micro
	if t.Status&statusNano != 0 {
		unit = nano
	}

	synchronized := 1.0
	if state == clockError {
		synchronized = 0
	}

	e.gauge("timex_sync_status", "Whether the clock is synchronized.", synchronized)
	e.gauge("timex_offset_seconds", "Offset from the reference clock.", float64(t.Offset)/unit)
	e.gauge("timex_frequency_adjustment_ratio", "Adjustment of the clock frequency.", 1+float64(t.Freq)/scaledPPM)
	e.gauge("timex_maxerror_seconds", "Maximum error.", float64(t.Maxerror)/micro)
	e.gauge("timex_estimated_error_seconds", "Estimated error.", float64(t.Esterror)/micro)
	e.gauge("timex_status", "Status bits of the clock.", float64(t.Status))
	e.gauge("timex_loop_time_constant", "Time constant of the phase-locked loop.", float64(t.Constant))
	e.gauge("timex_tick_seconds", "Time between clock ticks.", float64(t.Tick)/micro)
	e.gauge("timex_tai_offset_seconds", "Offset from International Atomic Time.", float64(t.Tai))

	return nil
}
