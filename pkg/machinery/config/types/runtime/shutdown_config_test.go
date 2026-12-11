// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime_test

import (
	_ "embed"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/config/types/runtime"
)

//go:embed testdata/shutdownconfig.yaml
var expectedShutdownConfigDocument []byte

func TestShutdownConfigMarshalStability(t *testing.T) {
	t.Parallel()

	cfg := runtime.NewShutdownConfigV1Alpha1()
	cfg.ShutdownTimeout = 15 * time.Minute

	marshaled, err := encoder.NewEncoder(cfg, encoder.WithComments(encoder.CommentsDisabled)).Encode()
	require.NoError(t, err)

	assert.Equal(t, expectedShutdownConfigDocument, marshaled)
}

func TestShutdownConfigLoad(t *testing.T) {
	t.Parallel()

	provider, err := configloader.NewFromBytes(expectedShutdownConfigDocument)
	require.NoError(t, err)

	docs := provider.Documents()
	require.Len(t, docs, 1)

	shutdownConfig, ok := docs[0].(*runtime.ShutdownConfigV1Alpha1)
	require.True(t, ok)

	assert.Equal(t, 15*time.Minute, shutdownConfig.Timeout())
	assert.Equal(t, 15*time.Minute, provider.ShutdownConfig().Timeout())
}

func TestShutdownConfigTimeoutDefault(t *testing.T) {
	t.Parallel()

	assert.Equal(t, runtime.DefaultShutdownTimeout, runtime.NewShutdownConfigV1Alpha1().Timeout())
}

func TestShutdownConfigValidate(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		timeout time.Duration

		expectedError string
	}{
		{
			name: "default",
		},
		{
			name:    "minimum",
			timeout: runtime.MinShutdownTimeout,
		},
		{
			name:    "maximum",
			timeout: runtime.MaxShutdownTimeout,
		},
		{
			name:          "too short",
			timeout:       time.Minute,
			expectedError: "shutdown timeout 1m0s is out of range: set a value between 3m0s and 24h0m0s, or leave it empty for the default of 10m0s",
		},
		{
			name:          "negative",
			timeout:       -time.Minute,
			expectedError: "shutdown timeout -1m0s is out of range: set a value between 3m0s and 24h0m0s, or leave it empty for the default of 10m0s",
		},
		{
			name:          "too long",
			timeout:       25 * time.Hour,
			expectedError: "shutdown timeout 25h0m0s is out of range: set a value between 3m0s and 24h0m0s, or leave it empty for the default of 10m0s",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cfg := runtime.NewShutdownConfigV1Alpha1()
			cfg.ShutdownTimeout = test.timeout

			_, err := cfg.Validate(validationMode{})
			if test.expectedError != "" {
				require.EqualError(t, err, test.expectedError)

				return
			}

			require.NoError(t, err)
		})
	}
}
