// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	otelsdklog "go.opentelemetry.io/otel/sdk/log"
	otelresource "go.opentelemetry.io/otel/sdk/resource"
	otelsdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"google.golang.org/grpc"
	grpccredentials "google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/siderolabs/talos/pkg/machinery/resources/runtime"
	"github.com/siderolabs/talos/pkg/machinery/version"
)

// telemetryProviders holds the active OTLP providers for nodeapi.
type telemetryProviders struct {
	tracerProvider *otelsdktrace.TracerProvider
	loggerProvider *otelsdklog.LoggerProvider
}

// initTelemetry reads runtime.TelemetryConfig from COSI and, when present,
// initializes OTLP trace and log providers. Returns nil (no-op) when
// telemetry is not configured or the config resource is absent.
func initTelemetry(ctx context.Context, st state.State) (*telemetryProviders, error) {
	cfg, err := safe.StateGetByID[*runtime.TelemetryConfig](ctx, st, runtime.TelemetryConfigID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return nil, nil //nolint:nilnil
		}

		return nil, fmt.Errorf("reading TelemetryConfig: %w", err)
	}

	spec := cfg.TypedSpec()
	if spec.Endpoint == "" {
		return nil, nil //nolint:nilnil
	}

	hostname, _ := os.Hostname() //nolint:errcheck

	res, err := buildResource(hostname, spec)
	if err != nil {
		return nil, fmt.Errorf("building otel resource: %w", err)
	}

	var dialOpts []grpc.DialOption

	if spec.Insecure {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	} else {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(grpccredentials.NewTLS(nil)))
	}

	connCtx, connCancel := context.WithTimeout(ctx, 10*time.Second)
	defer connCancel()

	conn, err := grpc.NewClient(spec.Endpoint, dialOpts...)
	if err != nil {
		return nil, fmt.Errorf("dialing OTLP endpoint %q: %w", spec.Endpoint, err)
	}

	traceExp, err := otlptracegrpc.New(connCtx, otlptracegrpc.WithGRPCConn(conn))
	if err != nil {
		conn.Close() //nolint:errcheck

		return nil, fmt.Errorf("creating trace exporter: %w", err)
	}

	tp := otelsdktrace.NewTracerProvider(
		otelsdktrace.WithResource(res),
		otelsdktrace.WithBatcher(traceExp),
	)

	logExp, err := otlploggrpc.New(connCtx, otlploggrpc.WithGRPCConn(conn))
	if err != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		tp.Shutdown(shutdownCtx) //nolint:errcheck
		conn.Close()             //nolint:errcheck

		return nil, fmt.Errorf("creating log exporter: %w", err)
	}

	lp := otelsdklog.NewLoggerProvider(
		otelsdklog.WithResource(res),
		otelsdklog.WithProcessor(otelsdklog.NewBatchProcessor(logExp)),
	)

	return &telemetryProviders{
		tracerProvider: tp,
		loggerProvider: lp,
	}, nil
}

// shutdown gracefully flushes and closes the providers.
func (tp *telemetryProviders) shutdown() {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if tp.tracerProvider != nil {
		tp.tracerProvider.Shutdown(shutdownCtx) //nolint:errcheck
	}

	if tp.loggerProvider != nil {
		tp.loggerProvider.Shutdown(shutdownCtx) //nolint:errcheck
	}
}

// wrapHandler wraps h with OTLP trace instrumentation when providers are active.
func (tp *telemetryProviders) wrapHandler(h http.Handler, name string) http.Handler {
	if tp == nil || tp.tracerProvider == nil {
		return h
	}

	return otelhttp.NewHandler(h, name,
		otelhttp.WithTracerProvider(tp.tracerProvider),
	)
}

// buildResource returns an OTLP resource for nodeapi with standard and user attributes.
func buildResource(hostname string, spec *runtime.TelemetryConfigSpec) (*otelresource.Resource, error) {
	attrs := make([]attribute.KeyValue, 0, 3+len(spec.ResourceAttributes))

	attrs = append(attrs,
		semconv.ServiceName(ServiceID),
		attribute.String("k8s.node.name", hostname),
		attribute.String("talos.version", version.Tag),
	)

	for k, v := range spec.ResourceAttributes {
		attrs = append(attrs, attribute.String(k, v))
	}

	res, err := otelresource.New(context.Background(),
		otelresource.WithAttributes(attrs...),
	)
	if err != nil {
		return nil, fmt.Errorf("building otel resource: %w", err)
	}

	return res, nil
}
