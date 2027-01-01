// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package metricsd_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"

	"github.com/siderolabs/talos/internal/app/metricsd"
	"github.com/siderolabs/talos/internal/app/metricsd/collector"
)

func startServer(t *testing.T, listen string, allowed ...string) string {
	t.Helper()

	logger := zaptest.NewLogger(t)

	c, err := collector.New(collector.Options{
		ProcPath: "collector/testdata/proc",
		SysPath:  "collector/testdata/sys",
		Services: func(context.Context) ([]collector.Service, error) { return nil, nil },
	}, logger)
	require.NoError(t, err)

	registry := prometheus.NewRegistry()
	require.NoError(t, registry.Register(c))

	prefixes := make([]netip.Prefix, 0, len(allowed))

	for _, s := range allowed {
		prefixes = append(prefixes, netip.MustParsePrefix(s))
	}

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", listen)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- metricsd.NewServer(registry, prefixes, logger).Run(ctx, listener) }()

	t.Cleanup(func() {
		cancel()

		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Error("the server did not stop")
		}
	})

	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)

	return "http://" + net.JoinHostPort("127.0.0.1", port)
}

func get(t *testing.T, url string) (int, string, error) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	require.NoError(t, err)

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}

	defer resp.Body.Close() //nolint:errcheck

	body, err := io.ReadAll(resp.Body)

	return resp.StatusCode, string(body), err
}

func TestServer(t *testing.T) {
	for _, test := range []struct {
		name    string
		listen  string
		allowed []string
		served  bool
	}{
		{name: "allowed", listen: "127.0.0.1:0", allowed: []string{"192.0.2.0/24", "127.0.0.0/8"}, served: true},
		{name: "IPv4 client on a dual-stack listener", listen: "[::]:0", allowed: []string{"127.0.0.0/8"}, served: true},
		{name: "other subnet", listen: "127.0.0.1:0", allowed: []string{"192.0.2.0/24"}},
		{name: "no subnets", listen: "127.0.0.1:0"},
	} {
		t.Run(test.name, func(t *testing.T) {
			url := startServer(t, test.listen, test.allowed...)

			status, body, err := get(t, url+"/metrics")

			if !test.served {
				require.Error(t, err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, status)
			assert.Contains(t, body, "\nnode_load1 0.52\n")

			status, _, err = get(t, url+"/debug/pprof/")
			require.NoError(t, err)
			assert.Equal(t, http.StatusNotFound, status)
		})
	}
}
