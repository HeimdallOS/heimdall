# Design 0006: OpenTelemetry push telemetry from all nodes

Status: proposed

## Summary

Every HeimdallOS node pushes logs, metrics and traces to a central OpenTelemetry Collector using OTLP/gRPC.
The collector endpoint is configured per-node in `MachineConfig` under a new `machine.telemetry` section.
Instrumentation lives in `machined` and `nodeapi`; no changes to the existing gRPC API surface.

## Why

The existing observability story has two gaps:

1. **No metrics export.** `perf.StatsController` writes CPU/memory snapshots to COSI resources every 30 s, but nothing forwards them anywhere — a Prometheus scraper would need per-node network access to every host.
2. **Logs are pull-only.** The `machine.logging` config can ship kernel logs over TCP/UDP (JSON-lines), but there is no path for structured application logs or traces.

OTLP push from every node closes both gaps without requiring inbound network access to node addresses.
A single collector (or an agent DaemonSet that forwards to a collector) receives everything uniformly.

## Goals

- Metrics: node CPU and memory forwarded as OTLP metrics from `machined` (sourced from COSI `perf.CPU` / `perf.Memory`).
- Logs: structured zap logs from `machined` and `nodeapi` forwarded as OTLP logs.
- Traces: HTTP request traces from `nodeapi` forwarded as OTLP traces.
- Configuration via `machine.telemetry` in `MachineConfig`; hot-reload without node restart via a COSI controller.
- Compatible with any OpenTelemetry Collector (Grafana Alloy, otelcol-contrib, etc.).
- No dependency on cluster existence: works before kube-apiserver is up.

## Non-goals

- Network I/O and disk I/O metrics in v1 (see "Out of scope for v1" below).
- Instrumenting Kubernetes workloads (kubelet, containerd) — that is the workload side.
- Replacing the existing `machine.logging` JSON-lines forwarding.
- Adding a Prometheus `/metrics` endpoint (kept as a follow-up).
- Per-signal enable flags (`metrics: true`, `logs: false`) — single `endpoint` field gates everything.
- mTLS to the collector — follow-up.
- Configurable trace sampling — always-on for v1.

### Out of scope for v1: network/disk metrics

`NetworkDeviceStats` and `DiskStats` are not COSI resources — they are served directly from `/proc`
by `v1alpha1_monitoring.go` and are only available via gRPC (`machine.MachineServer`).
`TelemetryExporterController` cannot subscribe to them as COSI inputs.

Options for a follow-up:
- Add COSI resources `NetworkStats.perf.talos.dev` / `DiskStats.perf.talos.dev` mirroring `perf.StatsController`.
- Have `TelemetryExporterController` call machined gRPC on loopback (adds coupling, less clean).

v1 exports CPU and memory only, following the same source as `perf.StatsController`.

---

## Configuration schema

A new top-level section under `machine:` in `MachineConfig`:

```yaml
machine:
  telemetry:
    endpoint: "otelcol.observability.svc:4317"   # OTLP/gRPC endpoint (required to enable)
    insecure: false                               # skip TLS verification (default false)
    interval: 30s                                # metrics export interval (default 30s, min 5s)
    resourceAttributes:                          # extra OTLP resource attributes (optional)
      deployment.environment: production
```

| Field                  | Type              | Default | Notes                                              |
|------------------------|-------------------|---------|----------------------------------------------------|
| `endpoint`           | string (host:port)| —       | Empty = telemetry disabled                        |
| `insecure`           | bool              | false   | Use when collector has no TLS                     |
| `interval`           | duration          | 30s     | Metrics push period; min 5 s enforced             |
| `resourceAttributes` | map[string]string | {}      | Merged into every OTLP export as resource attrs   |

Hot-reload: `TelemetryConfigController` watches `config.MachineConfig` and writes/destroys the
`runtime.TelemetryConfig` singleton. `TelemetryExporterController` watches that resource and
tears down and rebuilds the OTLP connection on every change. No node reboot required.

For nodeapi, telemetry is configured at startup by reading `runtime.TelemetryConfig` from COSI.
Because nodeapi does not watch the resource at runtime, `TelemetryExporterController` restarts
nodeapi via `system.Services().Restart(NodeAPIServiceID)` whenever the TelemetryConfig resource
changes. This is the same pattern used by `APIServiceConfigController` which drives apid restarts.

---

## Architecture

```
┌─────────────────────────────────────── machined ───────────────────────────────────────┐
│                                                                                         │
│  MachineConfig ──► TelemetryConfigController ──► runtime.TelemetryConfig (COSI)        │
│                                                              │                          │
│                                                              ▼                          │
│  ┌────────────────────────────────── TelemetryExporterController ──────────────────┐   │
│  │                                                                                  │   │
│  │  Waits for network.StatusSpec.AddressReady (like EventsSinkController)           │   │
│  │  OTLPMeterProvider  ◄── perf.CPU / perf.Memory (COSI weak inputs)               │   │
│  │  OTLPLoggerProvider ◄── zap core bridge (machined logs)                         │   │
│  │  OTLPTracerProvider ◄── registered globally (available for future gRPC traces)  │   │
│  │  Drainer integration ─── flush on machined shutdown                             │   │
│  │  On TelemetryConfig change: Restart(NodeAPIServiceID)                           │   │
│  │                                                                                  │   │
│  └──────────────────────────────────────────────────────────────────────────────────┘  │
└─────────────────────────────────────────────────────────────────────────────────────────┘

┌─────────────────────────────────────── nodeapi ────────────────────────────────────────┐
│                                                                                         │
│  startup: read runtime.TelemetryConfig from COSI (once, non-blocking)                  │
│                              │                                                          │
│                              ▼                                                          │
│  OTLPTracerProvider  ◄── otelhttp middleware on Server.ServeHTTP                       │
│  OTLPLoggerProvider  ◄── zap core bridge (nodeapi logs)                                │
└─────────────────────────────────────────────────────────────────────────────────────────┘
```

### Component breakdown

#### 1. `TelemetryConfigController` (new, `internal/app/machined/pkg/controllers/runtime/`)

Pattern: identical to `EventsSinkConfigController` and `KmsgLogConfigController`.

- Inputs: `config.MachineConfig` (weak)
- Outputs: `runtime.TelemetryConfig` (exclusive)
- Reads `cfg.Config().Machine().Telemetry()` from MachineConfig (via a new `config.Telemetry` interface).
- Writes endpoint / insecure / interval / resourceAttributes to COSI using
  `r.StartTrackingOutputs` + `safe.WriterModify` + `safe.CleanupOutputs`.
- When endpoint is empty: `CleanupOutputs` destroys the resource → exporter shuts down.

#### 2. `runtime.TelemetryConfig` (new COSI resource, `pkg/machinery/resources/runtime/`)

```go
// TelemetryConfigID is a singleton resource ID.
const TelemetryConfigID resource.ID = "telemetry"

// TelemetryConfigSpec describes configuration for OTLP telemetry export.
//
//gotagsrewrite:gen
type TelemetryConfigSpec struct {
    Endpoint           string            `yaml:"endpoint"           protobuf:"1"`
    Insecure           bool              `yaml:"insecure"           protobuf:"2"`
    Interval           time.Duration     `yaml:"interval"           protobuf:"3"`
    ResourceAttributes map[string]string `yaml:"resourceAttributes" protobuf:"4"`
}
```

`time.Duration` is serialised as int64 nanoseconds in protobuf, which is the established pattern
in this codebase (see `WatchdogTimerConfigSpec` which uses the same approach).

#### 3. `TelemetryExporterController` (new, `internal/app/machined/pkg/controllers/runtime/`)

- Inputs: `runtime.TelemetryConfig` (weak), `perf.CPU` (weak), `perf.Memory` (weak)
- Outputs: none (side-effect controller — established pattern, see `EventsSinkController`)
- Holds a `*machinedruntime.Drainer` for graceful shutdown (same as `EventsSinkController`).
- On start: calls `networkutils.WaitForNetworkReady(status.AddressReady)` before dialling.
- On TelemetryConfig change: tears down existing OTLP connection, dials new one, registers
  non-global providers (stored on the controller struct, not via `otel.SetMeterProvider`),
  then calls `system.Services().Restart(NodeAPIServiceID)` so nodeapi picks up the new config.
- On perf resource change: records observations via the MeterProvider instruments.
- Log bridge: wraps the passed `*zap.Logger` with `go.opentelemetry.io/contrib/bridges/otelzap`.
- Graceful shutdown: subscribes to the Drainer, calls `provider.Shutdown(ctx)` on drain signal,
  then cancels the drain subscription — same pattern as `EventsSinkController`.

> **Note on global providers:** Providers are stored on the controller struct, not set globally
> via `otel.SetMeterProvider` / `otel.SetTracerProvider`. This avoids silently capturing
> otelgrpc middleware (already in go.mod as indirect) and other packages that pick up global providers.
> nodeapi initialises its own providers independently at startup.

#### 4. `config.Telemetry` interface (new, `pkg/machinery/config/config/machine.go`)

```go
// Telemetry describes OTLP telemetry export configuration.
type Telemetry interface {
    Endpoint() string
    Insecure() bool
    Interval() time.Duration
    ResourceAttributes() map[string]string
}
```

Added to the `MachineConfig` interface as `Telemetry() Telemetry` (returns nil when not configured).

#### 5. nodeapi startup instrumentation (`internal/app/nodeapi/main.go`)

After connecting to machined, `run()` reads `runtime.TelemetryConfig` once via `c.COSI`
(non-blocking: `state.IsNotFoundError` → skip). When present:

1. Creates `TracerProvider` and `LoggerProvider` with OTLP/gRPC exporters.
2. Adds resource attributes (`service.name=nodeapi`, `k8s.node.name`, `talos.version`).
3. Wraps `Server.ServeHTTP` with `otelhttp.NewHandler`.
4. Calls `provider.Shutdown(ctx)` deferred before return.

nodeapi is restarted by `TelemetryExporterController` whenever config changes.

---

## New direct dependencies (go.mod)

| Package | Role |
|---|---|
| `go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc` | metrics push |
| `go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc` | trace push |
| `go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc` | log push |
| `go.opentelemetry.io/otel/sdk/metric` | MeterProvider + PeriodicReader (separate module from otel/sdk) |
| `go.opentelemetry.io/otel/sdk/log` | LoggerProvider + BatchProcessor (separate module from otel/sdk) |
| `go.opentelemetry.io/contrib/bridges/otelzap` | zap → OTLP log bridge |

All core `go.opentelemetry.io/otel` packages (`otel`, `otel/sdk`, `otel/log`, `otel/metric`, `otel/trace`)
are already present as indirect. This adds **6 genuinely new modules** (`sdk/metric` and `sdk/log`
are separate Go modules, not sub-packages of `otel/sdk`).

---

## Metrics exported

| Metric name | Source | Unit |
|---|---|---|
| `system.cpu.time` (per state, per CPU) | `perf.CPU` COSI | s |
| `system.memory.usage` (by state: used/free/cached/buffers) | `perf.Memory` COSI | By |

These follow the [OpenTelemetry semantic conventions for system metrics](https://opentelemetry.io/docs/specs/semconv/system/).

Resource attributes on every export:
- `service.name`: `machined` or `nodeapi`
- `k8s.node.name`: hostname
- `talos.version`: from `version.Tag`
- Any user-supplied `resourceAttributes` from MachineConfig

---

## Security

- TLS is on by default (`insecure: false`). The collector must present a valid certificate.
- No credentials are stored in MachineConfig; mTLS with a secret file is a follow-up.
- nodeapi reads TelemetryConfig over the existing Unix socket — no new network surface.
- OTLP providers are non-global (stored on the controller struct), preventing accidental capture
  by other instrumented packages.

---

## Implementation plan — two PRs

### PR 1: schema, COSI resource, config controller

1. Add `config.Telemetry` interface to `pkg/machinery/config/config/machine.go`.
2. Add `MachineTelemetry *TelemetryConfig` to `v1alpha1_types.go`, `v1alpha1_types_doc.go`,
   `v1alpha1_provider.go`, and validation in `v1alpha1_validation.go`.
3. Add `runtime.TelemetryConfig` COSI resource to `pkg/machinery/resources/runtime/`.
4. Add `TelemetryConfigController` to `internal/app/machined/pkg/controllers/runtime/`.
5. Register the controller in the runtime bootstrap.
6. Unit tests for the config controller (fake MachineConfig → TelemetryConfig COSI resource).

### PR 2: exporter, nodeapi, go.mod

1. Add 6 new OTLP/bridge modules to `go.mod`; run `go mod tidy`.
2. Add `TelemetryExporterController` (OTLP providers, perf metrics, zap bridge, network wait, drain).
3. Register the exporter controller in the runtime bootstrap.
4. Instrument nodeapi startup (`run()` in `main.go`, `ServeHTTP` wrapping).
5. Tests: exporter controller with fake COSI state; nodeapi test asserting spans are emitted when
   TelemetryConfig is present.

---

## Open questions

1. Should `interval` also control the log batch flush period, or keep them decoupled (separate field)?
2. How to handle exporter errors (collector unreachable): log locally at warn level, or expose a
   health condition in COSI (like `EventSinkHealthCondition`)?
3. Should network/disk metrics be added in PR 2 via new COSI resources, or via loopback gRPC?
4. Binary size impact: OTLP SDK + gRPC exporters add ~5-8 MB to the initramfs binary (musl/arm64).
   Needs measurement after PR 2.
