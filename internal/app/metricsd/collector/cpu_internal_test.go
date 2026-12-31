// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package collector

import (
	"testing"

	"github.com/prometheus/procfs"
	"github.com/stretchr/testify/assert"
)

func TestMonotonicCPUTimes(t *testing.T) {
	c := &Collector{}

	next := func(idle, iowait float64) (float64, float64) {
		times := c.monotonicCPUTimes(map[int64]procfs.CPUStat{0: {Idle: idle, Iowait: iowait}})

		return times[0][idleMode], times[0][idleMode+1]
	}

	for _, test := range []struct {
		name                 string
		idle, iowait         float64
		wantIdle, wantIowait float64
	}{
		{"first", 100, 10, 100, 10},
		{"forward", 101, 11, 101, 11},
		{"idle goes back a little", 100.5, 12, 101, 12},
		{"iowait goes back", 102, 5, 102, 12},
		{"replugged", 1, 0, 1, 0},
		{"forward again", 2, 1, 2, 1},
	} {
		idle, iowait := next(test.idle, test.iowait)

		assert.InDelta(t, test.wantIdle, idle, 0, test.name)
		assert.InDelta(t, test.wantIowait, iowait, 0, test.name)
	}

	c.monotonicCPUTimes(map[int64]procfs.CPUStat{1: {Idle: 1}})
	assert.NotContains(t, c.cpuTimes, int64(0), "a CPU that is gone is forgotten")
}
