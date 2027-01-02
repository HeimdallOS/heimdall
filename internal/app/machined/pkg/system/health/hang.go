// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package health

import (
	"context"
	"errors"
	"fmt"
)

// maxPatience limits how far the restarts of a service which keeps hanging move apart. It is a multiple of
// [Settings.RestartAfter].
const maxPatience = 16

// RestartFunc restarts the service for the given reason.
type RestartFunc func(reason error)

// hangDetector decides when a service hangs and has to be restarted.
//
// Only checks which ran into their timeout count. Any other failure shows that something still works, and on
// a node without enough CPU time a few of them say nothing, so it takes many in a row.
type hangDetector struct {
	restartAfter int
	restart      RestartFunc

	// patience is how many checks in a row the service may leave unanswered. It doubles with each restart.
	patience int

	unanswered int
	healthy    int
}

func newHangDetector(settings *Settings, restart RestartFunc) *hangDetector {
	return &hangDetector{restartAfter: settings.RestartAfter, patience: settings.RestartAfter, restart: restart}
}

// observe takes the result of a check, and restarts the service if it hangs.
func (d *hangDetector) observe(err error) {
	if d.restart == nil || d.restartAfter <= 0 {
		return
	}

	if err == nil {
		d.healthy++
	} else {
		d.healthy = 0
	}

	// a service which hangs again shortly after a restart does not get its first patience back
	if d.healthy >= d.patience {
		d.patience = d.restartAfter
	}

	if !errors.Is(err, context.DeadlineExceeded) {
		d.unanswered = 0

		return
	}

	d.unanswered++

	if d.unanswered < d.patience {
		return
	}

	d.restart(fmt.Errorf("%d health checks in a row got no answer, the last one: %w", d.unanswered, err))

	d.unanswered = 0
	d.patience = min(2*d.patience, maxPatience*d.restartAfter)
}
