// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	server "github.com/siderolabs/talos/internal/app/machined/internal/server/v1alpha1"
	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime/v1alpha1"
	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/config"
	machineconfig "github.com/siderolabs/talos/pkg/machinery/resources/config"
)

type rollbackState struct {
	runtime.State
	store rollbackStore
}

func (s *rollbackState) V1Alpha2() runtime.V1Alpha2State { return &s.store }

type rollbackStore struct {
	runtime.V1Alpha2State
	mu                        sync.Mutex
	active, saved, slow, fail config.Provider
}

func (s *rollbackStore) GetConfig(context.Context) (config.Provider, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.active, nil
}

func (s *rollbackStore) SetConfig(_ context.Context, id string, cfg config.Provider) error {
	if cfg == s.slow {
		// let a rollback timer which was started too early fire before the write completes
		time.Sleep(2 * tryTimeout)
		synctest.Wait()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if cfg == s.fail {
		return errors.New("injected write failure")
	}

	if id == machineconfig.ActiveID {
		s.active = cfg
	} else {
		s.saved = cfg
	}

	return nil
}

type rollbackConfig struct{ config.Provider }

const tryTimeout = time.Second

func TestTryRollback(t *testing.T) {
	t.Parallel()

	const (
		try      = machine.ApplyConfigurationRequest_TRY
		staged   = machine.ApplyConfigurationRequest_STAGED
		noReboot = machine.ApplyConfigurationRequest_NO_REBOOT
	)

	base, trial, next := &rollbackConfig{}, &rollbackConfig{}, &rollbackConfig{}

	for _, test := range []struct {
		name string
		// slow is the configuration which takes longer to write than the rollback timeout
		slow config.Provider
		// then is what happens while the trial is active
		then func(*testing.T, *v1alpha1.Runtime, *rollbackStore)
		// wantActive and wantSaved are the configurations after the rollback timeout
		wantActive, wantSaved config.Provider
	}{
		{
			name:       "trial is rolled back",
			wantActive: base,
			wantSaved:  base,
		},
		{
			name:       "slow write does not outlive the timeout",
			slow:       trial,
			wantActive: base,
			wantSaved:  base,
		},
		{
			name: "staged configuration leaves the trial alone",
			then: func(t *testing.T, rt *v1alpha1.Runtime, _ *rollbackStore) {
				require.NoError(t, server.ApplyConfigMode(rt, next, staged, 0))
				require.Same(t, trial, rt.ConfigContainer())
			},
			wantActive: base,
			wantSaved:  next,
		},
		{
			name: "failed write keeps the deadline",
			then: func(t *testing.T, rt *v1alpha1.Runtime, store *rollbackStore) {
				store.fail = next
				require.Error(t, server.ApplyConfigMode(rt, next, noReboot, 0))
			},
			wantActive: base,
			wantSaved:  base,
		},
		{
			name: "applied configuration ends the trial",
			then: func(t *testing.T, rt *v1alpha1.Runtime, _ *rollbackStore) {
				require.NoError(t, server.ApplyConfigMode(rt, next, noReboot, 0))
			},
			wantActive: next,
			wantSaved:  next,
		},
		{
			name: "second trial gets its own deadline and the first base",
			then: func(t *testing.T, rt *v1alpha1.Runtime, _ *rollbackStore) {
				require.NoError(t, server.ApplyConfigMode(rt, next, try, 2*tryTimeout))

				time.Sleep(tryTimeout)
				synctest.Wait()
				require.Same(t, next, rt.ConfigContainer())
			},
			wantActive: base,
			wantSaved:  base,
		},
		{
			name: "failed second trial does not extend the first",
			then: func(t *testing.T, rt *v1alpha1.Runtime, store *rollbackStore) {
				store.fail = next
				require.Error(t, server.ApplyConfigMode(rt, next, try, time.Hour))
			},
			wantActive: base,
			wantSaved:  base,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				state := &rollbackState{store: rollbackStore{active: base, saved: base, slow: test.slow}}
				rt := v1alpha1.NewRuntime(state, nil, nil)

				require.NoError(t, server.ApplyConfigMode(rt, trial, try, tryTimeout))
				require.Same(t, trial, rt.ConfigContainer())

				if test.then != nil {
					test.then(t, rt, &state.store)
				}

				time.Sleep(3 * tryTimeout)
				synctest.Wait()

				require.Same(t, test.wantActive, rt.ConfigContainer())
				require.Same(t, test.wantSaved, state.store.saved)
			})
		})
	}
}
