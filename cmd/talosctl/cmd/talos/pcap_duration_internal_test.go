// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// startCapture plays a node that sends the header after setup and then a packet every second. Like the
// stream of the client, the capture ends with an error when ctx is canceled or the connection breaks.
func startCapture(ctx context.Context, setup, breaks time.Duration) io.Reader {
	r, w := io.Pipe()

	go func() {
		broken := time.After(breaks)

		for wait, data := setup, "header"; ; wait, data = time.Second, ".packet" {
			select {
			case <-time.After(wait):
				w.Write([]byte(data)) //nolint:errcheck // the pipe has a reader until the end of the test
			case <-broken:
				w.CloseWithError(status.Error(codes.Unavailable, "connection lost"))

				return
			case <-ctx.Done():
				w.CloseWithError(status.FromContextError(ctx.Err()).Err())

				return
			}
		}
	}()

	return r
}

func TestTimedCapture(t *testing.T) {
	t.Parallel()

	const never = time.Hour

	for _, test := range []struct {
		name          string
		setup         time.Duration
		breaks        time.Duration
		interrupted   time.Duration
		expected      string
		expectedTime  time.Duration
		expectedError string
	}{
		{
			name:         "ends without an error when the duration has passed",
			setup:        10 * time.Millisecond,
			breaks:       never,
			interrupted:  never,
			expected:     "header.packet.packet",
			expectedTime: 2510 * time.Millisecond,
		},
		{
			name:         "does not count the time the node takes to start",
			setup:        10 * time.Second,
			breaks:       never,
			interrupted:  never,
			expected:     "header.packet.packet",
			expectedTime: 12500 * time.Millisecond,
		},
		{
			name:          "gives up on a node that does not start",
			setup:         never,
			breaks:        never,
			interrupted:   never,
			expectedTime:  captureStartTimeout,
			expectedError: "the node did not start the capture within 30s, try again when it is less busy: rpc error: code = Canceled desc = context canceled",
		},
		{
			name:          "reports a connection that breaks",
			setup:         10 * time.Millisecond,
			breaks:        1500 * time.Millisecond,
			interrupted:   never,
			expected:      "header.packet",
			expectedTime:  1500 * time.Millisecond,
			expectedError: "reading the packet capture: rpc error: code = Unavailable desc = connection lost",
		},
		{
			name:          "reports that the user stopped it",
			setup:         10 * time.Millisecond,
			breaks:        never,
			interrupted:   1500 * time.Millisecond,
			expected:      "header.packet",
			expectedTime:  1500 * time.Millisecond,
			expectedError: "reading the packet capture: rpc error: code = Canceled desc = context canceled",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, stop := context.WithCancel(t.Context())
				defer stop()

				interrupt := time.AfterFunc(test.interrupted, stop)
				defer interrupt.Stop()

				begin := time.Now()

				captured, err := io.ReadAll(newTimedCapture(startCapture(ctx, test.setup, test.breaks), 2500*time.Millisecond, stop))

				assert.Equal(t, test.expected, string(captured))
				assert.Equal(t, test.expectedTime, time.Since(begin))

				if test.expectedError == "" {
					assert.NoError(t, err)
				} else {
					assert.EqualError(t, err, test.expectedError)
				}
			})
		})
	}
}
