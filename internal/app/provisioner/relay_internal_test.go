// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provisioner

import (
	"context"
	"io"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
)

func listen(t *testing.T) net.Listener {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	t.Cleanup(func() { listener.Close() }) //nolint:errcheck // the relay may have closed it

	return listener
}

func TestRelayPassesBothDirectionsOn(t *testing.T) {
	target, front := listen(t), listen(t)

	go func() {
		conn, err := target.Accept()
		if err != nil {
			return
		}

		defer conn.Close() //nolint:errcheck // the test ends

		request, _ := io.ReadAll(conn)                 //nolint:errcheck // the answer shows it
		conn.Write(append([]byte("got "), request...)) //nolint:errcheck // the test reads it
	}()

	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error)

	go func() {
		served <- Relay{Target: target.Addr().String(), Logger: zaptest.NewLogger(t)}.Serve(ctx, front)
	}()

	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", front.Addr().String())
	require.NoError(t, err)

	_, err = conn.Write([]byte("hello"))
	require.NoError(t, err)

	tcp, ok := conn.(*net.TCPConn)
	require.True(t, ok)
	require.NoError(t, tcp.CloseWrite())

	answer, err := io.ReadAll(conn)
	require.NoError(t, err)
	assert.Equal(t, "got hello", string(answer))

	cancel()
	require.NoError(t, <-served)
}
