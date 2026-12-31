// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// captureStartTimeout is how long a node may take to start a capture that has a duration.
const captureStartTimeout = 30 * time.Second

// timedCapture is a packet capture that ends when its duration has passed.
//
// The time counts from the first bytes of the node, the header of the pcap file. A busy node can take
// seconds to set the capture up, and none of them would show a packet.
type timedCapture struct {
	capture  io.Reader
	duration time.Duration
	timer    *time.Timer
	timeIsUp atomic.Bool
	started  bool
}

// newTimedCapture limits a capture that ends with an error once stop is called.
func newTimedCapture(capture io.Reader, duration time.Duration, stop context.CancelFunc) *timedCapture {
	timed := &timedCapture{capture: capture, duration: duration}

	timed.timer = time.AfterFunc(captureStartTimeout, func() {
		timed.timeIsUp.Store(true)
		stop()
	})

	return timed
}

// Read implements io.Reader. The end of the duration is the end of the file, and not an error.
func (c *timedCapture) Read(p []byte) (int, error) {
	n, err := c.capture.Read(p)

	if n > 0 && !c.started {
		c.started = true
		c.timer.Reset(c.duration)
	}

	timeIsUp := c.timeIsUp.Load()

	switch {
	case err == nil:
		return n, nil
	case errors.Is(err, io.EOF), timeIsUp && c.started:
		return n, io.EOF
	case timeIsUp:
		return n, fmt.Errorf("the node did not start the capture within %s, try again when it is less busy: %w", captureStartTimeout, err)
	default:
		return n, fmt.Errorf("reading the packet capture: %w", err)
	}
}
