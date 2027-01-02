// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package action

import (
	"bytes"
	"context"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
)

func TestRebootInterrupts(t *testing.T) {
	for _, tc := range []struct {
		name              string
		confirm, finished bool
		want              int
	}{
		{"declining stops the wait", false, false, 0},
		{"confirmation forces the current boot", true, false, 1},
		{"a node that finished during confirmation is skipped", true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			w := &rebootWait{active: map[string]rebootStatus{}, output: &out}
			signals := make(chan struct{}, 2)
			calls := 0
			w.confirm = func(context.Context) bool {
				require.Contains(t, out.String(), "unmount")
				require.Contains(t, out.String(), "8m30s left")
				if tc.finished {
					w.finish("worker")
				}
				return tc.confirm
			}
			w.force = func(_ context.Context, node, boot string) error {
				require.Equal(t, "worker", node)
				require.Equal(t, "original", boot)
				calls++
				return nil
			}
			w.start("worker", "original")
			w.observe("worker", client.Event{Payload: &machineapi.PhaseEvent{Phase: "unmount"}})
			w.observe("worker", client.Event{Payload: &machineapi.TaskEvent{Task: "shutdownDeadline", Message: "stopping for 1m30s of 10m0s: phase"}})
			signals <- struct{}{}
			signals <- struct{}{}
			w.listen(ctx, signals, cancel, func() {})
			require.Contains(t, out.String(), "Press Ctrl+C again")
			require.Contains(t, out.String(), "Type yes")
			require.Equal(t, tc.want, calls)
		})
	}
}

func TestUnavailableShutdownDeadline(t *testing.T) {
	for _, message := range []string{"", "stopping for invalid of 3m:", "stopping for -1s of 3m:"} {
		_, ok := remaining(message)
		require.False(t, ok)
	}
}

type pendingTerminal struct{ ready bool }

func (p *pendingTerminal) Read(dst []byte) (int, error) {
	if !p.ready {
		p.ready = true
		return 0, syscall.EAGAIN
	}
	return copy(dst, "yes\n"), nil
}

func TestWaitForCompleteConfirmation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		require.True(t, readConfirmation(t.Context(), &pendingTerminal{}))
		for _, input := range []string{"", "no\n", "\n", "yes", "yesterday\n"} {
			require.False(t, readConfirmation(t.Context(), strings.NewReader(input)))
		}
	})
}
