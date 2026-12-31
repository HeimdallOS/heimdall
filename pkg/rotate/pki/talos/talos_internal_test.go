// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWaitBeforeSwitch(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		opts Options

		expected time.Duration
	}{
		{
			name: "no wait by default",
		},
		{
			name:     "wait",
			opts:     Options{WaitBeforeSwitch: 5 * time.Minute},
			expected: 5 * time.Minute,
		},
		{
			name: "dry run",
			opts: Options{WaitBeforeSwitch: 5 * time.Minute, DryRun: true},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				test.opts.Printf = t.Logf
				r := rotator{opts: test.opts}

				start := time.Now()

				require.NoError(t, r.waitBeforeSwitch(t.Context()))
				assert.Equal(t, test.expected, time.Since(start))
			})
		})
	}
}

func TestWaitBeforeSwitchInterrupted(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()

		r := rotator{opts: Options{WaitBeforeSwitch: 5 * time.Minute, Printf: t.Logf}}

		start := time.Now()

		err := r.waitBeforeSwitch(ctx)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.ErrorContains(t, err, "the nodes still use the old one")
		assert.Equal(t, time.Minute, time.Since(start))
	})
}

func TestPrepareNewCA(t *testing.T) {
	t.Parallel()

	ca, err := x509.NewSelfSignedCertificateAuthority(x509.Organization("talos"))
	require.NoError(t, err)

	newCA := x509.NewCertificateAndKeyFromCertificateAuthority(ca)
	errSave := errors.New("disk is full")

	for _, test := range []struct {
		name    string
		dryRun  bool
		saveErr error

		expected []byte
	}{
		{
			name:     "saved",
			expected: newCA.Crt,
		},
		{
			name:     "failure stops the rotation",
			saveErr:  errSave,
			expected: newCA.Crt,
		},
		{
			name:   "dry run",
			dryRun: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var saved []byte

			r := rotator{opts: Options{
				DryRun:     test.dryRun,
				NewTalosCA: newCA,
				SaveNewCA: func(certificate []byte) error {
					saved = certificate

					return test.saveErr
				},
				Printf: t.Logf,
			}}

			require.ErrorIs(t, r.prepareNewCA(), test.saveErr)
			assert.Equal(t, string(test.expected), string(saved))
		})
	}
}
