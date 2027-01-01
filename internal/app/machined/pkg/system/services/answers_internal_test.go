// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckAnswers(t *testing.T) {
	t.Parallel()

	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

	withTLS := httptest.NewTLSServer(ok)
	t.Cleanup(withTLS.Close)

	withoutTLS := httptest.NewServer(ok)
	t.Cleanup(withoutTLS.Close)

	hold := func(conn net.Conn) {
		<-t.Context().Done()
		conn.Close() //nolint:errcheck
	}

	for _, test := range []struct {
		name    string
		address string
		want    string
	}{
		{name: "TLS", address: withTLS.Listener.Addr().String()},
		{name: "plain HTTP", address: withoutTLS.Listener.Addr().String()},
		{name: "closes every connection", address: listen(t, func(conn net.Conn) { conn.Close() })}, //nolint:errcheck
		{name: "hangs before it accepts", address: listen(t, nil), want: "the process does not answer"},
		{name: "hangs after it accepted", address: listen(t, hold), want: "the process does not answer"},
		{name: "not running", address: closedAddress(t), want: "connection refused"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()

			err := checkAnswers(ctx, test.address)

			if test.want == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, test.want)
			}
		})
	}
}

// listen returns the address of a server which passes its connections to handle, or accepts none if handle
// is nil.
func listen(t *testing.T, handle func(net.Conn)) string {
	t.Helper()

	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	t.Cleanup(func() { listener.Close() }) //nolint:errcheck

	if handle != nil {
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}

				handle(conn)
			}
		}()
	}

	return listener.Addr().String()
}

func closedAddress(t *testing.T) string {
	t.Helper()

	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, listener.Close())

	return listener.Addr().String()
}
