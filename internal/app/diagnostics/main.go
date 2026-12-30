// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"

	"google.golang.org/grpc"

	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/startup"
)

// Main is the entrypoint of a diagnostics process, which machined starts as /usr/bin/diagnostics
// for one request (package launcher).
//
// Its standard input is a socket connected to machined. It serves the API on that socket and ends
// when machined closes it. The only argument lists the DNS servers of the node as JSON, so the
// process needs no access to machined.
func Main() {
	if err := run(os.Args[1:]); err != nil {
		// machined adds the last lines of this output to the error of the request
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	startup.LimitMaxProcs(constants.DiagnosticsMaxProcs)

	if len(args) != 1 {
		return fmt.Errorf("expected the DNS servers of the node as the only argument, got %d arguments", len(args))
	}

	var nameservers []Nameserver

	if err := json.Unmarshal([]byte(args[0]), &nameservers); err != nil {
		return fmt.Errorf("reading the DNS servers of the node: %w", err)
	}

	// FileConn duplicates the descriptor
	conn, err := net.FileConn(os.Stdin)
	if err != nil {
		return fmt.Errorf("standard input is not a socket: %w", err)
	}

	os.Stdin.Close() //nolint:errcheck

	server := grpc.NewServer()

	diagnostics.RegisterDiagnosticsServer(server, NewService(func(context.Context) ([]Nameserver, error) {
		return nameservers, nil
	}))

	// the listener is closed when machined closes the connection
	if err = server.Serve(newConnListener(conn)); err != nil && !errors.Is(err, net.ErrClosed) {
		return fmt.Errorf("serving the request: %w", err)
	}

	return nil
}

// connListener is a listener with a single connection: it accepts it once, and is closed when the
// connection is.
type connListener struct {
	conn   net.Conn
	accept chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newConnListener(conn net.Conn) *connListener {
	l := &connListener{
		conn:   conn,
		accept: make(chan net.Conn, 1),
		closed: make(chan struct{}),
	}

	l.accept <- &listenerConn{Conn: conn, listener: l}

	return l
}

// Accept implements net.Listener.
func (l *connListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.accept:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

// Close implements net.Listener.
func (l *connListener) Close() error {
	l.once.Do(func() { close(l.closed) })

	return nil
}

// Addr implements net.Listener.
func (l *connListener) Addr() net.Addr {
	return l.conn.LocalAddr()
}

// listenerConn closes its listener together with the connection.
type listenerConn struct {
	net.Conn

	listener *connListener
}

// Close implements net.Conn.
func (c *listenerConn) Close() error {
	c.listener.Close() //nolint:errcheck

	return c.Conn.Close() //nolint:wrapcheck // the caller expects the error of the connection
}
