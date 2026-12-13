// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package action

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/siderolabs/go-retry/retry"
	"github.com/stretchr/testify/assert"
)

// answer is what the fake node returns to one check.
type answer struct {
	bootID   string
	bootErr  error
	ready    bool
	readyErr error
}

// scriptedNode answers each check with the next answer in its script and
// repeats the last one when the script runs out.
type scriptedNode struct {
	script []answer
	calls  int
}

func (n *scriptedNode) current() answer {
	return n.script[min(n.calls, len(n.script)-1)]
}

func (n *scriptedNode) BootID(context.Context) (string, error) {
	a := n.current()

	return a.bootID, a.bootErr
}

func (n *scriptedNode) Ready(context.Context) (bool, error) {
	a := n.current()
	n.calls++

	return a.ready, a.readyErr
}

func TestCheckRebootedAndReady(t *testing.T) {
	t.Parallel()

	up := answer{bootID: "new", ready: true}
	refused := errors.New("connection refused")

	for _, tc := range []struct {
		name      string
		preBootID string
		script    []answer
		retryable string
	}{
		{
			name:      "passes when the node rebooted and stays ready for every check",
			preBootID: "old",
			script:    []answer{up},
		},
		{
			name:      "waits while the node still runs the old boot",
			preBootID: "old",
			script:    []answer{{bootID: "old", ready: true}},
			retryable: "didn't reboot yet",
		},
		{
			name:      "waits while the rebooted node is not ready",
			preBootID: "old",
			script:    []answer{{bootID: "new"}},
			retryable: "the node is not ready yet",
		},
		{
			name:      "starts over when the API stops answering after the first check",
			preBootID: "old",
			script:    []answer{up, {bootErr: refused}},
			retryable: "reading the boot ID: connection refused",
		},
		{
			name:      "starts over when the node is ready only for a moment",
			preBootID: "old",
			script:    []answer{up, up, {bootID: "new"}},
			retryable: "the node is not ready yet",
		},
		{
			name:      "waits for readiness without the permission to read the boot ID",
			preBootID: unauthorizedBootIDFallback,
			script:    []answer{{bootErr: errors.New("must not be called"), ready: true}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			node := &scriptedNode{script: tc.script}

			err := checkRebootedAndReady(t.Context(), node, tc.preBootID, 0)
			if tc.retryable == "" {
				assert.NoError(t, err)

				return
			}

			assert.ErrorContains(t, err, tc.retryable)

			// the tracker runs the check under retry, which gives up only on unexpected errors
			err = retry.Constant(20*time.Millisecond, retry.WithUnits(5*time.Millisecond)).RetryWithContext(t.Context(),
				func(ctx context.Context) error {
					return checkRebootedAndReady(ctx, node, tc.preBootID, 0)
				})
			assert.True(t, retry.IsTimeout(err), "the tracker must keep retrying, got %v", err)
		})
	}
}

func TestCheckRebootedAndReadyStopsWhenTheContextEnds(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := checkRebootedAndReady(ctx, &scriptedNode{script: []answer{{bootID: "new", ready: true}}}, "old", time.Hour)
	assert.ErrorIs(t, err, context.Canceled)
}
