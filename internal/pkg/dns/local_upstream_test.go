// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package dns_test

import (
	"net"
	"testing"
	"time"

	dnssrv "github.com/miekg/dns"
	"github.com/stretchr/testify/require"
)

// localDNSUpstream keeps transport failures independent of the runner's routes.
// A negative response code deliberately drops requests to exercise client timeout.
func localDNSUpstream(t *testing.T, code int) string {
	t.Helper()

	listener, err := (&net.ListenConfig{}).ListenPacket(t.Context(), "udp4", "127.0.0.1:0")
	require.NoError(t, err)

	started := make(chan struct{})
	server := &dnssrv.Server{
		PacketConn:        listener,
		NotifyStartedFunc: func() { close(started) },
		Handler: dnssrv.HandlerFunc(func(writer dnssrv.ResponseWriter, request *dnssrv.Msg) {
			if code < 0 {
				return
			}

			response := new(dnssrv.Msg)
			response.SetRcode(request, code)

			if err := writer.WriteMsg(response); err != nil {
				t.Errorf("writing local DNS response: %v", err)
			}
		}),
	}
	done := make(chan error, 1)
	go func() { done <- server.ActivateAndServe() }()

	t.Cleanup(func() {
		require.NoError(t, server.Shutdown())
		require.NoError(t, <-done)
	})

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("local DNS upstream did not start")
	}

	return listener.LocalAddr().String()
}
