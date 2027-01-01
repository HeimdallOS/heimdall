// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package health

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// observeMany returns after which of the checks the service was restarted, counted from 1.
func observeMany(d *hangDetector, count int, err error) []int {
	var (
		restarts []int
		current  int
	)

	d.restart = func(error) { restarts = append(restarts, current) }

	for current = 1; current <= count; current++ {
		d.observe(err)
	}

	return restarts
}

func TestHangDetector(t *testing.T) {
	t.Parallel()

	noAnswer := fmt.Errorf("the process does not answer: %w", context.DeadlineExceeded)
	refused := errors.New("connection refused")

	t.Run("waits longer before each further restart", func(t *testing.T) {
		t.Parallel()

		d := newHangDetector(&Settings{RestartAfter: 2}, nil)

		// 2, 4, 8, 16, 32 and then always 32 more
		assert.Equal(t, []int{2, 6, 14, 30, 62, 94, 126}, observeMany(d, 130, noAnswer))
	})

	t.Run("one answer is enough to start over", func(t *testing.T) {
		t.Parallel()

		for _, answer := range []error{nil, refused} {
			d := newHangDetector(&Settings{RestartAfter: 3}, nil)

			assert.Empty(t, observeMany(d, 2, noAnswer))
			assert.Empty(t, observeMany(d, 1, answer))
			assert.Equal(t, []int{3}, observeMany(d, 3, noAnswer))
		}
	})

	t.Run("gets its first patience back after a healthy time", func(t *testing.T) {
		t.Parallel()

		d := newHangDetector(&Settings{RestartAfter: 2}, nil)

		require.Equal(t, []int{2}, observeMany(d, 2, noAnswer))

		observeMany(d, 3, nil)
		require.Equal(t, []int{4}, observeMany(d, 4, noAnswer), "three healthy checks are not enough after one restart")

		observeMany(d, 8, nil)
		assert.Equal(t, []int{2}, observeMany(d, 2, noAnswer))
	})

	t.Run("other failures never restart the service", func(t *testing.T) {
		t.Parallel()

		assert.Empty(t, observeMany(newHangDetector(&Settings{RestartAfter: 1}, nil), 100, refused))
	})

	t.Run("is off by default", func(t *testing.T) {
		t.Parallel()

		assert.Empty(t, observeMany(newHangDetector(&DefaultSettings, nil), 100, noAnswer))
	})
}
