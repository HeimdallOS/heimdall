// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cli

import (
	"context"
	"os"
	"sync/atomic"
)

type interruptsKey struct{}
type interrupts struct{ target atomic.Pointer[chan struct{}] }

// CaptureInterrupts diverts Ctrl+C until release. SIGTERM always cancels
// the command. A command without WithContextC receives no signals here.
func CaptureInterrupts(ctx context.Context) (<-chan struct{}, func()) {
	s, ok := ctx.Value(interruptsKey{}).(*interrupts)
	if !ok {
		return nil, func() {}
	}
	ch := make(chan struct{}, 2)
	s.target.Store(&ch)
	return ch, func() { s.target.CompareAndSwap(&ch, nil) }
}

func (s *interrupts) divert(sig os.Signal) bool {
	if sig != os.Interrupt {
		return false
	}
	ch := s.target.Load()
	if ch == nil {
		return false
	}
	select {
	case *ch <- struct{}{}:
		return true
	default:
		return false
	}
}
