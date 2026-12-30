// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provisioner

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"go.uber.org/zap"
)

// dialTimeout bounds how long a client waits for a Service that has no machine behind it.
const dialTimeout = 5 * time.Second

// Relay passes TCP connections on to one address.
//
// kubectl can't forward a port to a virtual machine: the pod that runs it has given its address
// away. It can forward one to the pod of the provisioner, which passes the connection on to the
// Service of the cluster.
type Relay struct {
	// Target is the address of the Service, host:port.
	Target string
	Logger *zap.Logger
}

// Serve accepts connections until ctx ends, and waits for those that are open.
func (r Relay) Serve(ctx context.Context, listener net.Listener) error {
	stop := context.AfterFunc(ctx, func() { listener.Close() }) //nolint:errcheck // Accept reports it
	defer stop()

	var open sync.WaitGroup
	defer open.Wait()

	for {
		conn, err := listener.Accept()
		if ctx.Err() != nil {
			if conn != nil {
				conn.Close() //nolint:errcheck // the program ends
			}

			return nil
		}

		if err != nil {
			return fmt.Errorf("accepting a connection on %s: %w", listener.Addr(), err)
		}

		open.Go(func() {
			if err := r.pass(ctx, conn); err != nil {
				r.Logger.Info("connection not passed on", zap.String("target", r.Target), zap.Error(err))
			}
		})
	}
}

func (r Relay) pass(ctx context.Context, from net.Conn) error {
	defer from.Close() //nolint:errcheck // both sides are done

	to, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", r.Target)
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", r.Target, err)
	}

	defer to.Close() //nolint:errcheck // both sides are done

	stop := context.AfterFunc(ctx, func() {
		from.Close() //nolint:errcheck // ends the copies below
		to.Close()   //nolint:errcheck // ends the copies below
	})
	defer stop()

	var copies sync.WaitGroup

	copies.Go(func() { copyHalf(to, from) })
	copies.Go(func() { copyHalf(from, to) })
	copies.Wait()

	return nil
}

// copyHalf copies one direction and tells the receiver when it ends. How a connection ends is the
// business of its two sides, so its errors stop here.
func copyHalf(to, from net.Conn) {
	io.Copy(to, from) //nolint:errcheck // see above

	if half, ok := to.(*net.TCPConn); ok {
		half.CloseWrite() //nolint:errcheck // see above
	}
}
