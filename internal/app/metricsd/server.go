// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package metricsd serves the operating system metrics of the node to Prometheus.
package metricsd

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

const (
	// maxScrapes is the number of scrapes at a time, enough for a pair of Prometheus servers and a person.
	maxScrapes = 3

	// scrapeTimeout is the default scrape timeout of Prometheus.
	scrapeTimeout = 10 * time.Second

	headerTimeout   = 5 * time.Second
	idleTimeout     = 3 * time.Minute
	shutdownTimeout = 5 * time.Second
	maxHeaderBytes  = 16 << 10
)

// Server serves the metrics on /metrics.
type Server struct {
	gatherer  prometheus.Gatherer
	logger    *zap.Logger
	allowed   []netip.Prefix
	tlsConfig *tls.Config
}

// NewServer creates a server that accepts connections from the allowed subnets only.
//
// It speaks plain HTTP if there is no TLS configuration.
func NewServer(gatherer prometheus.Gatherer, allowed []netip.Prefix, tlsConfig *tls.Config, logger *zap.Logger) *Server {
	return &Server{
		gatherer:  gatherer,
		allowed:   allowed,
		tlsConfig: tlsConfig,
		logger:    logger,
	}
}

// Run serves on the listeners until the context is canceled or a listener fails.
func (s *Server) Run(ctx context.Context, listeners ...net.Listener) error {
	errorLog, err := zap.NewStdLogAt(s.logger, zap.WarnLevel)
	if err != nil {
		return fmt.Errorf("creating the error log: %w", err)
	}

	// Every handshake that fails ends up here, and so does the health check of machined, which only
	// connects. The client gets the reason too.
	connectionLog, err := zap.NewStdLogAt(s.logger, zap.DebugLevel)
	if err != nil {
		return fmt.Errorf("creating the connection log: %w", err)
	}

	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(s.gatherer, promhttp.HandlerOpts{
		ErrorLog: errorLog,
		// one bad metric should not hide the others
		ErrorHandling:       promhttp.ContinueOnError,
		MaxRequestsInFlight: maxScrapes,
		Timeout:             scrapeTimeout,
	}))

	server := &http.Server{
		Handler:           mux,
		TLSConfig:         s.tlsConfig,
		ErrorLog:          connectionLog,
		ReadHeaderTimeout: headerTimeout,
		ReadTimeout:       headerTimeout,
		WriteTimeout:      scrapeTimeout + headerTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}

	eg, ctx := errgroup.WithContext(ctx)

	for _, listener := range listeners {
		eg.Go(func() error {
			err := s.serve(server, &filteredListener{Listener: listener, server: s})
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}

			return fmt.Errorf("serving on %s: %w", listener.Addr(), err)
		})
	}

	eg.Go(func() error {
		<-ctx.Done()

		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()

		if err := server.Shutdown(shutdownCtx); err != nil {
			return server.Close()
		}

		return nil
	})

	return eg.Wait() //nolint:wrapcheck // the functions above wrap their errors
}

func (s *Server) serve(server *http.Server, listener net.Listener) error {
	if s.tlsConfig != nil {
		return server.ServeTLS(listener, "", "") //nolint:wrapcheck // the caller does
	}

	return server.Serve(listener) //nolint:wrapcheck // the caller does
}

func (s *Server) isAllowed(addr net.Addr) bool {
	addrPort, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return false
	}

	// a listener on [::] reports IPv4 clients as ::ffff:192.0.2.1, and a prefix never matches a zone
	ip := addrPort.Addr().Unmap().WithZone("")

	return slices.ContainsFunc(s.allowed, func(prefix netip.Prefix) bool { return prefix.Contains(ip) })
}

// filteredListener closes the connections from other subnets before anything is read from them,
// so that such a client reaches neither the TLS nor the HTTP code.
type filteredListener struct {
	net.Listener

	server *Server
}

// Accept implements net.Listener.
func (l *filteredListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err //nolint:wrapcheck // http.Server looks for a net.Error to retry after a temporary one
		}

		if l.server.isAllowed(conn.RemoteAddr()) {
			return conn, nil
		}

		l.server.logger.Debug("connection from a subnet that is not allowed", zap.Stringer("remote", conn.RemoteAddr()))

		conn.Close() //nolint:errcheck
	}
}
