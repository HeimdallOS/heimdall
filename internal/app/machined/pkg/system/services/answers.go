// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"time"

	"github.com/siderolabs/talos/internal/app/machined/pkg/system/health"
)

// answersHealthSettings goes with [checkAnswers]. The process has to do some work for its answer, so on a
// busy node it needs more time than the kernel needs to open a connection.
//
// A service which gives no answer for a minute is restarted, so these settings are only for services which
// lose nothing in a restart. etcd for example could lose its quorum.
var answersHealthSettings = func() health.Settings {
	settings := health.DefaultSettings
	settings.Timeout = 3 * time.Second
	settings.RestartAfter = int(time.Minute / settings.Period)

	return settings
}()

// checkAnswers starts a TLS handshake with the service which listens on address.
//
// To open a connection is not enough, because the kernel accepts it for a process which hangs. Only the
// process itself can answer the handshake. Any answer will do, also a refusal or an HTTP error.
func checkAnswers(ctx context.Context, address string) error {
	var d net.Dialer

	conn, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", address, err)
	}

	defer conn.Close() //nolint:errcheck

	// the handshake fails, because no system service has a certificate for this name from a public
	// authority, but the process has to answer before that
	client := tls.Client(conn, &tls.Config{ServerName: "localhost"})

	if err = client.HandshakeContext(ctx); err != nil && ctx.Err() != nil {
		return fmt.Errorf("%s accepts connections, but the process does not answer: %w", address, ctx.Err())
	}

	return nil
}
