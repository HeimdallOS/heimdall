// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package helpers

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"github.com/siderolabs/gen/channel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1alpha1res "github.com/siderolabs/talos/pkg/machinery/resources/v1alpha1"
)

func TestWaitForKubeletRestart(t *testing.T) {
	t.Parallel()

	const timeout = 5 * time.Minute

	kubelet := resource.NewMetadata(v1alpha1res.NamespaceName, v1alpha1res.ServiceType, "kubelet", resource.VersionUndefined)

	start := func(ctx context.Context, t *testing.T, st state.State, healthy bool) {
		service := v1alpha1res.NewService("kubelet")
		service.TypedSpec().Running = true
		service.TypedSpec().Healthy = healthy

		assert.NoError(t, st.Create(ctx, service))
	}

	for _, test := range []struct {
		name string
		// node is what happens on the node while the caller waits
		node func(ctx context.Context, t *testing.T, st state.State, cancel context.CancelFunc)

		expectedErr   string
		expectedAfter time.Duration
	}{
		{
			name: "restart",
			node: func(ctx context.Context, t *testing.T, st state.State, _ context.CancelFunc) {
				time.Sleep(time.Second)
				assert.NoError(t, st.Destroy(ctx, kubelet))
				time.Sleep(9 * time.Second)
				start(ctx, t, st, false)
				time.Sleep(10 * time.Second)

				_, err := safe.StateUpdateWithConflicts(ctx, st, kubelet, func(service *v1alpha1res.Service) error {
					service.TypedSpec().Healthy = true

					return nil
				})
				assert.NoError(t, err)
			},
			expectedAfter: 20 * time.Second,
		},
		{
			name:          "it does not stop",
			node:          func(context.Context, *testing.T, state.State, context.CancelFunc) {},
			expectedErr:   "kubelet has not restarted within 5m0s",
			expectedAfter: timeout,
		},
		{
			name: "it does not come back",
			node: func(ctx context.Context, t *testing.T, st state.State, _ context.CancelFunc) {
				assert.NoError(t, st.Destroy(ctx, kubelet))
			},
			expectedErr:   "kubelet has stopped, but it is not healthy again after 5m0s",
			expectedAfter: timeout,
		},
		{
			name: "it comes back unhealthy",
			node: func(ctx context.Context, t *testing.T, st state.State, _ context.CancelFunc) {
				assert.NoError(t, st.Destroy(ctx, kubelet))
				start(ctx, t, st, false)
			},
			expectedErr:   "kubelet has stopped, but it is not healthy again after 5m0s",
			expectedAfter: timeout,
		},
		{
			name: "interrupted by the user",
			node: func(_ context.Context, _ *testing.T, _ state.State, cancel context.CancelFunc) {
				time.Sleep(time.Minute)
				cancel()
			},
			expectedErr:   "interrupted while waiting for the kubelet to restart: context canceled",
			expectedAfter: time.Minute,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				st := state.WrapCore(inmem.NewState())
				start(ctx, t, st, true)

				watchCh := make(chan safe.WrappedStateEvent[*v1alpha1res.Service])
				require.NoError(t, safe.StateWatch(ctx, st, kubelet, watchCh))

				initial := <-watchCh
				require.Equal(t, state.Created, initial.Type())

				begin := time.Now()

				go test.node(ctx, t, st, cancel)

				err := waitForKubeletRestart(ctx, watchCh, timeout)

				assert.Equal(t, test.expectedAfter, time.Since(begin))

				if test.expectedErr == "" {
					require.NoError(t, err)
				} else {
					require.EqualError(t, err, test.expectedErr)
				}
			})
		})
	}
}

// brokenWatch reports an error and then nothing else, as the client does if it loses the connection.
type brokenWatch struct {
	state.CoreStateWatcher
}

var errBrokenWatch = errors.New("connection lost")

func (brokenWatch) Watch(ctx context.Context, _ resource.Pointer, ch chan<- state.Event, _ ...state.WatchOption) error {
	go channel.SendWithContext(ctx, ch, state.Event{Type: state.Errored, Error: errBrokenWatch})

	return nil
}

func TestWaitForKubeletRestartWatchError(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		watchCh := make(chan safe.WrappedStateEvent[*v1alpha1res.Service])
		require.NoError(t, safe.StateWatch(t.Context(), brokenWatch{}, v1alpha1res.NewService("kubelet").Metadata(), watchCh))

		begin := time.Now()

		require.ErrorIs(t, waitForKubeletRestart(t.Context(), watchCh, time.Hour), errBrokenWatch)
		assert.Zero(t, time.Since(begin))
	})
}
