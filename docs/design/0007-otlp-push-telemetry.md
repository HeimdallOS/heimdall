# Design 0007: Push telemetry to an OpenTelemetry Collector

Status: proposed
Tracking: HeimdallOS/heimdall#328

## Summary

A HeimdallOS node pushes logs, metrics and traces to a central OpenTelemetry
Collector over OTLP/gRPC. The collector endpoint is configured through a new
standalone document `TelemetryConfig` — a separate document of its own, like
`NodeMetricsConfig`, not a field under `machine`. This keeps the v1alpha1
machine configuration unchanged so that nodes with telemetry configured can
still run unmodified Talos and be managed by talosctl, Terraform and Omni.

## Why

Two push-specific gaps remain after the existing observability features:

1. **Pull is not always reachable.** metricsd (#219, TLS in #277) already serves
   node metrics for Prometheus, and an OpenTelemetry Collector can read that
   endpoint with its Prometheus receiver. However, when nodes are behind NAT or
   a firewall, the collector cannot reach individual node addresses. OTLP push
   from each node closes this gap without requiring inbound access.

2. **Logs speak a different protocol.** `machine.logging` forwards service logs
   as JSON-lines over TCP/UDP, and `KmsgLogConfig` does the same for kernel
   logs. An OTLP-native pipeline (Grafana Alloy, otelcol-contrib) can ingest
   these only with a custom adapter. Pushing over OTLP integrates with standard
   collectors out of the box.

3. **Traces don't exist yet.** HTTP request traces from the node API (nodeapi)
   have no export path today. OTLP traces are the natural first implementation.

The combination — push-based, OTLP protocol, traces — is new territory. The
existing pull metrics and log forwarding remain unchanged and keep working.

## Goals

- Each node pushes to a configured OTLP/gRPC collector endpoint.
- Signals in scope: **metrics** (CPU, memory), **logs** (machined, nodeapi),
  **traces** (nodeapi HTTP requests). Which of these are included and in what
  order is an open question for #328.
- Configuration lives in a standalone `TelemetryConfig` document, not under
  `machine:`, so the v1alpha1 format stays compatible with Talos.
- Hot-reload: changing the document restarts the exporter without rebooting the
  node.
- Compatible with any OpenTelemetry Collector (Grafana Alloy, otelcol-contrib).
- Works before the cluster exists (machined connects to the collector directly,
  not through kube-apiserver).

## Non-goals

- Replacing metricsd or the existing log forwarding — both stay.
- Metrics that duplicate metricsd (see open question 2).
- Removing `talosctl` compatibility or changing the v1alpha1 machine config
  format.
- mTLS to the collector — follow-up.
- Configurable trace sampling — always-on for v1.

---

## Configuration

A new document kind, following the pattern of `NodeMetricsConfig`:

```yaml
apiVersion: v1alpha1
kind: TelemetryConfig
endpoint: "otelcol.observability.svc:4317"   # required; empty disables telemetry
insecure: false                               # skip TLS verification (default false)
interval: 30s                                 # metrics push interval (default 30s, min 5s)
resourceAttributes:                           # extra OTLP resource attributes (optional)
  deployment.environment: production
```

This document is a sibling of `NodeMetricsConfig`, `EventSinkConfig`,
`KmsgLogConfig` and the other runtime documents. It is not a field under
`machine:` and does not appear in the v1alpha1 machine configuration schema,
so nodes with this document can still run unmodified Talos.

---

## Architecture

```
┌─────────────────────────────────────── machined ───────────────────────────────────────┐
│                                                                                         │
│  TelemetryConfig document ──► TelemetryConfigController ──► runtime.TelemetryConfig    │
│                                                    (COSI singleton)         │           │
│                                                                              ▼          │
│  ┌────────────────────────────────── TelemetryExporterController ───────────────────┐  │
│  │  Waits for network.StatusSpec.AddressReady                                       │  │
│  │  OTLPMeterProvider  ◄── perf.CPU / perf.Memory (COSI)                           │  │
│  │  OTLPLoggerProvider ◄── zap core bridge (machined logs)                         │  │
│  │  OTLPTracerProvider ◄── (available for future machined gRPC traces)             │  │
│  │  Drainer integration ─── graceful flush on shutdown                             │  │
│  │  On config change: Restart(NodeAPIServiceID)                                    │  │
│  └──────────────────────────────────────────────────────────────────────────────────┘  │
└─────────────────────────────────────────────────────────────────────────────────────────┘

┌─────────────────────────────────────── nodeapi ────────────────────────────────────────┐
│  Reads runtime.TelemetryConfig from COSI once at startup (non-fatal if absent)         │
│  OTLPTracerProvider ◄── otelhttp middleware on Server.ServeHTTP                        │
│  OTLPLoggerProvider ◄── zap core bridge                                                │
└─────────────────────────────────────────────────────────────────────────────────────────┘
```

### Key components

**TelemetryConfigController** — reads the `TelemetryConfig` document from COSI
and writes/destroys a `runtime.TelemetryConfig` singleton resource. Follows the
pattern of `EventsSinkConfigController` and `KmsgLogConfigController`.

**TelemetryExporterController** — side-effect controller (no COSI outputs), like
`EventsSinkController`. Watches `runtime.TelemetryConfig` + `perf.CPU` /
`perf.Memory`; waits for network readiness before dialling; initialises
non-global OTLP providers; stores perf snapshots in atomics read by the SDK
collection callbacks; closes the gRPC connection on shutdown.

**nodeapi** — reads `runtime.TelemetryConfig` from COSI once at startup
(non-fatal); wraps `ServeHTTP` with `otelhttp.NewHandler`; shuts down providers
on exit. Restarted by `TelemetryExporterController` on config change.

---

## New direct dependencies (go.mod)

| Package | Role |
|---|---|
| `go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc` | metrics push |
| `go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc` | trace push |
| `go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc` | log push |
| `go.opentelemetry.io/otel/sdk/metric` | MeterProvider + PeriodicReader |
| `go.opentelemetry.io/otel/sdk/log` | LoggerProvider + BatchProcessor |
| `go.opentelemetry.io/contrib/bridges/otelzap` | zap → OTLP log bridge |

All core `go.opentelemetry.io/otel` packages are already present as indirect.
Binary size impact: ~4.3 MB added to the init binary, ~1 MB compressed.

---

## Metrics exported (v1)

| Metric name | Source | Unit |
|---|---|---|
| `system.cpu.time` (per state) | `perf.CPU` COSI | s |
| `system.memory.usage` (by state) | `perf.Memory` COSI | By |

These follow [OTel semantic conventions for system metrics](https://opentelemetry.io/docs/specs/semconv/system/).
Attribute names: `cpu.mode` and `system.memory.state` (semconv v1.26+).

Network I/O and disk I/O are out of scope for v1 — those stats are not COSI
resources today. A follow-up could add `NetworkStats.perf.talos.dev` /
`DiskStats.perf.talos.dev` mirroring the existing `perf.StatsController`.

---

## Open questions (for #328)

1. Which signals do we ship in v1 — metrics, logs, traces, or a subset?
2. If metrics are pushed, should they come from metricsd so that pull and push
   show identical numbers, or is the COSI-based snapshot acceptable?
3. Is machined (PID 1) the right process to hold the collector connection, or
   should a separate process (like metricsd) own it?
4. Traces contain the request path, query string and client address. Is that
   acceptable for everyone who can read the collector?
5. Should the `interval` field control only metrics, or also the log batch
   flush period?
6. mTLS to the collector — v1 or follow-up?
