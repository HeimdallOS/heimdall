// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/siderolabs/gen/optional"
	"go.opentelemetry.io/contrib/bridges/otelzap"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/metric"
	otelsdklog "go.opentelemetry.io/otel/sdk/log"
	otelsdkmetric "go.opentelemetry.io/otel/sdk/metric"
	otelresource "go.opentelemetry.io/otel/sdk/resource"
	otelsdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	networkutils "github.com/siderolabs/talos/internal/app/machined/pkg/controllers/network/utils"
	machinedruntime "github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system"
	syssvc "github.com/siderolabs/talos/internal/app/machined/pkg/system/services"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
	"github.com/siderolabs/talos/pkg/machinery/resources/perf"
	"github.com/siderolabs/talos/pkg/machinery/resources/runtime"
	"github.com/siderolabs/talos/pkg/machinery/version"
)

// TelemetryServiceManager is the subset of the service manager used by TelemetryExporterController.
type TelemetryServiceManager interface {
	IsRunning(id string) (system.Service, bool, error)
	Stop(ctx context.Context, serviceIDs ...string) (err error)
	Start(serviceIDs ...string) error
}

// TelemetryExporterController watches runtime.TelemetryConfig and exports OTLP
// metrics (CPU/memory from COSI perf resources) and logs (via zap bridge) to the
// configured collector. It also restarts nodeapi when the config changes so that
// nodeapi can initialize its own OTLP providers with the new endpoint.
type TelemetryExporterController struct {
	Drainer          *machinedruntime.Drainer
	V1Alpha1Services TelemetryServiceManager

	drainSub *machinedruntime.DrainSubscription

	// active OTLP providers — non-nil when a connection is established
	meterProvider  *otelsdkmetric.MeterProvider
	loggerProvider *otelsdklog.LoggerProvider
	tracerProvider *otelsdktrace.TracerProvider

	// zap core bridge — added to the logger when providers are initialized
	zapCore zapcore.Core
}

// Name implements controller.Controller interface.
func (ctrl *TelemetryExporterController) Name() string {
	return "runtime.TelemetryExporterController"
}

// Inputs implements controller.Controller interface.
func (ctrl *TelemetryExporterController) Inputs() []controller.Input {
	return nil
}

// Outputs implements controller.Controller interface.
func (ctrl *TelemetryExporterController) Outputs() []controller.Output {
	return nil
}

// Run implements controller.Controller interface.
//
//nolint:gocyclo,cyclop
func (ctrl *TelemetryExporterController) Run(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if ctrl.drainSub == nil {
		ctrl.drainSub = ctrl.Drainer.Subscribe()
	}

	defer func() {
		if ctrl.drainSub != nil {
			ctrl.drainSub.Cancel()
		}
	}()

	defer ctrl.shutdownProviders(logger)

	if err := networkutils.WaitForNetworkReady(
		ctx, r,
		func(status *network.StatusSpec) bool {
			return status.AddressReady
		},
		[]controller.Input{
			{
				Namespace: runtime.NamespaceName,
				Type:      runtime.TelemetryConfigType,
				ID:        optional.Some(runtime.TelemetryConfigID),
				Kind:      controller.InputWeak,
			},
			{
				Namespace: perf.NamespaceName,
				Type:      perf.CPUType,
				ID:        optional.Some(perf.CPUID),
				Kind:      controller.InputWeak,
			},
			{
				Namespace: perf.NamespaceName,
				Type:      perf.MemoryType,
				ID:        optional.Some(perf.MemoryID),
				Kind:      controller.InputWeak,
			},
		},
	); err != nil {
		return fmt.Errorf("error waiting for network: %w", err)
	}

	for {
		select {
		case <-ctx.Done():
			return nil

		case <-ctrl.drainSub.EventCh():
			return nil

		case <-r.EventCh():
		}

		if err := ctrl.handleConfigChange(ctx, r, logger); err != nil {
			return err
		}
	}
}

// handleConfigChange reads TelemetryConfig from COSI and (re-)initializes OTLP providers.
//
//nolint:gocyclo
func (ctrl *TelemetryExporterController) handleConfigChange(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	cfg, err := safe.ReaderGetByID[*runtime.TelemetryConfig](ctx, r, runtime.TelemetryConfigID)
	if err != nil && !state.IsNotFoundError(err) {
		return fmt.Errorf("error getting telemetry config: %w", err)
	}

	if cfg == nil {
		// Telemetry disabled — shut down providers if they were running.
		if ctrl.meterProvider != nil {
			ctrl.shutdownProviders(logger)
			ctrl.restartNodeAPI(ctx, logger)
		}

		return nil
	}

	spec := cfg.TypedSpec()

	// Re-initialize providers whenever the config changes (endpoint, interval, etc.).
	ctrl.shutdownProviders(logger)

	if err = ctrl.initProviders(ctx, spec, logger); err != nil {
		logger.Warn("failed to initialize OTLP providers", zap.Error(err))

		return nil
	}

	ctrl.restartNodeAPI(ctx, logger)

	// Record current perf observations now that providers are up.
	ctrl.recordPerf(ctx, r, logger)

	return nil
}

// initProviders dials the OTLP collector and creates MeterProvider, LoggerProvider and TracerProvider.
func (ctrl *TelemetryExporterController) initProviders(ctx context.Context, spec *runtime.TelemetryConfigSpec, logger *zap.Logger) error {
	hostname, _ := os.Hostname() //nolint:errcheck

	res, err := newTelemetryResource(hostname, spec)
	if err != nil {
		return fmt.Errorf("building otel resource: %w", err)
	}

	dialOpts := []grpc.DialOption{}
	if spec.Insecure {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	} else {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(credentials.NewTLS(nil)))
	}

	connCtx, connCancel := context.WithTimeout(ctx, 10*time.Second)
	defer connCancel()

	conn, err := grpc.NewClient(spec.Endpoint, dialOpts...)
	if err != nil {
		return fmt.Errorf("dialing OTLP endpoint %q: %w", spec.Endpoint, err)
	}

	// Metrics
	metricExp, err := otlpmetricgrpc.New(connCtx, otlpmetricgrpc.WithGRPCConn(conn))
	if err != nil {
		conn.Close() //nolint:errcheck

		return fmt.Errorf("creating metric exporter: %w", err)
	}

	interval := spec.Interval
	if interval < 5*time.Second {
		interval = 30 * time.Second
	}

	ctrl.meterProvider = otelsdkmetric.NewMeterProvider(
		otelsdkmetric.WithResource(res),
		otelsdkmetric.WithReader(
			otelsdkmetric.NewPeriodicReader(metricExp, otelsdkmetric.WithInterval(interval)),
		),
	)

	// Traces
	traceExp, err := otlptracegrpc.New(connCtx, otlptracegrpc.WithGRPCConn(conn))
	if err != nil {
		ctrl.shutdownProviders(logger)
		conn.Close() //nolint:errcheck

		return fmt.Errorf("creating trace exporter: %w", err)
	}

	ctrl.tracerProvider = otelsdktrace.NewTracerProvider(
		otelsdktrace.WithResource(res),
		otelsdktrace.WithBatcher(traceExp),
	)

	// Logs
	logExp, err := otlploggrpc.New(connCtx, otlploggrpc.WithGRPCConn(conn))
	if err != nil {
		ctrl.shutdownProviders(logger)
		conn.Close() //nolint:errcheck

		return fmt.Errorf("creating log exporter: %w", err)
	}

	ctrl.loggerProvider = otelsdklog.NewLoggerProvider(
		otelsdklog.WithResource(res),
		otelsdklog.WithProcessor(otelsdklog.NewBatchProcessor(logExp)),
	)

	ctrl.zapCore = otelzap.NewCore("machined", otelzap.WithLoggerProvider(ctrl.loggerProvider))

	logger.Info("OTLP telemetry initialized",
		zap.String("endpoint", spec.Endpoint),
		zap.Duration("interval", interval),
	)

	return nil
}

// shutdownProviders gracefully shuts down all active providers.
func (ctrl *TelemetryExporterController) shutdownProviders(logger *zap.Logger) {
	if ctrl.meterProvider != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := ctrl.meterProvider.Shutdown(shutdownCtx); err != nil {
			logger.Warn("error shutting down meter provider", zap.Error(err))
		}

		ctrl.meterProvider = nil
	}

	if ctrl.tracerProvider != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := ctrl.tracerProvider.Shutdown(shutdownCtx); err != nil {
			logger.Warn("error shutting down tracer provider", zap.Error(err))
		}

		ctrl.tracerProvider = nil
	}

	if ctrl.loggerProvider != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := ctrl.loggerProvider.Shutdown(shutdownCtx); err != nil {
			logger.Warn("error shutting down logger provider", zap.Error(err))
		}

		ctrl.loggerProvider = nil
	}

	ctrl.zapCore = nil
}

// recordPerf reads perf.CPU and perf.Memory COSI resources and records their values as OTLP metrics.
func (ctrl *TelemetryExporterController) recordPerf(ctx context.Context, r controller.Reader, logger *zap.Logger) {
	if ctrl.meterProvider == nil {
		return
	}

	meter := ctrl.meterProvider.Meter("machined")

	cpuRes, err := safe.ReaderGetByID[*perf.CPU](ctx, r, perf.CPUID)
	if err != nil && !state.IsNotFoundError(err) {
		logger.Warn("error reading perf CPU resource", zap.Error(err))
	}

	if cpuRes != nil {
		ctrl.recordCPU(meter, cpuRes.TypedSpec(), logger)
	}

	memRes, err := safe.ReaderGetByID[*perf.Memory](ctx, r, perf.MemoryID)
	if err != nil && !state.IsNotFoundError(err) {
		logger.Warn("error reading perf Memory resource", zap.Error(err))
	}

	if memRes != nil {
		ctrl.recordMemory(meter, memRes.TypedSpec(), logger)
	}
}

// recordCPU records CPU time observations from a CPUSpec.
func (ctrl *TelemetryExporterController) recordCPU(meter metric.Meter, spec *perf.CPUSpec, logger *zap.Logger) {
	cpuTime, err := meter.Float64ObservableCounter(
		"system.cpu.time",
		metric.WithDescription("Seconds the CPU spent in each mode"),
		metric.WithUnit("s"),
	)
	if err != nil {
		logger.Warn("error creating system.cpu.time instrument", zap.Error(err))

		return
	}

	states := []struct {
		name  string
		value float64
	}{
		{"user", spec.CPUTotal.User},
		{"system", spec.CPUTotal.System},
		{"idle", spec.CPUTotal.Idle},
		{"iowait", spec.CPUTotal.Iowait},
		{"irq", spec.CPUTotal.Irq},
		{"softirq", spec.CPUTotal.SoftIrq},
		{"steal", spec.CPUTotal.Steal},
		{"nice", spec.CPUTotal.Nice},
	}

	_, err = meter.RegisterCallback(func(_ context.Context, obs metric.Observer) error {
		for _, s := range states {
			obs.ObserveFloat64(cpuTime, s.value,
				metric.WithAttributes(attribute.String("cpu.state", s.name)),
			)
		}

		return nil
	}, cpuTime)
	if err != nil {
		logger.Warn("error registering CPU callback", zap.Error(err))
	}
}

// recordMemory records memory usage observations from a MemorySpec.
func (ctrl *TelemetryExporterController) recordMemory(meter metric.Meter, spec *perf.MemorySpec, logger *zap.Logger) {
	memUsage, err := meter.Int64ObservableGauge(
		"system.memory.usage",
		metric.WithDescription("Memory in use by state"),
		metric.WithUnit("By"),
	)
	if err != nil {
		logger.Warn("error creating system.memory.usage instrument", zap.Error(err))

		return
	}

	states := []struct {
		name  string
		value uint64
	}{
		{"used", spec.MemUsed},
		{"free", spec.MemAvailable},
		{"cached", spec.Cached},
		{"buffers", spec.Buffers},
		{"slab", spec.Slab},
	}

	_, err = meter.RegisterCallback(func(_ context.Context, obs metric.Observer) error {
		for _, s := range states {
			obs.ObserveInt64(memUsage, int64(s.value), //nolint:gosec
				metric.WithAttributes(attribute.String("memory.state", s.name)),
			)
		}

		return nil
	}, memUsage)
	if err != nil {
		logger.Warn("error registering memory callback", zap.Error(err))
	}
}

// restartNodeAPI stops and starts nodeapi so it picks up the new TelemetryConfig.
func (ctrl *TelemetryExporterController) restartNodeAPI(ctx context.Context, logger *zap.Logger) {
	if ctrl.V1Alpha1Services == nil {
		return
	}

	_, running, err := ctrl.V1Alpha1Services.IsRunning(syssvc.NodeAPIServiceID)
	if err != nil || !running {
		return
	}

	if err = ctrl.V1Alpha1Services.Stop(ctx, syssvc.NodeAPIServiceID); err != nil {
		logger.Warn("error stopping nodeapi for telemetry restart", zap.Error(err))

		return
	}

	if err = ctrl.V1Alpha1Services.Start(syssvc.NodeAPIServiceID); err != nil {
		logger.Warn("error starting nodeapi after telemetry restart", zap.Error(err))
	}
}

// newTelemetryResource builds an OTLP resource with standard and user-supplied attributes.
func newTelemetryResource(hostname string, spec *runtime.TelemetryConfigSpec) (*otelresource.Resource, error) {
	attrs := make([]attribute.KeyValue, 0, 3+len(spec.ResourceAttributes))
	attrs = append(attrs,
		semconv.ServiceName("machined"),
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
