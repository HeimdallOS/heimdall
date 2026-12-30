// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cli

import (
	"context"
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInterruptsOnlyDivertedWhileWaiting(t *testing.T) {
	s := &interrupts{}
	require.False(t, s.divert(os.Interrupt))
	ch, release := CaptureInterrupts(context.WithValue(t.Context(), interruptsKey{}, s))
	require.False(t, s.divert(syscall.SIGTERM))
	for range 2 {
		require.True(t, s.divert(os.Interrupt))
		<-ch
	}
	release()
	require.False(t, s.divert(os.Interrupt))
}
