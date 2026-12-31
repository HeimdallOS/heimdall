---
description: |
    NodeMetricsConfig is a node metrics config document.
    NodeMetricsConfig makes the node serve its operating system metrics to Prometheus.

    The metrics are available at `/metrics` under the names that node-exporter uses, so that existing
    dashboards and alerts keep working. They cover CPU, memory, pressure, disks, filesystems, network,
    clock and the state of the services.

    Without this document the node does not serve them.
title: NodeMetricsConfig
---

<!-- markdownlint-disable -->









{{< highlight yaml >}}
apiVersion: v1alpha1
kind: NodeMetricsConfig
# The addresses and ports to listen on, at least one.
listenAddresses:
    - 0.0.0.0:9100
# The subnets that may connect, at least one.
allowedSubnets:
    - 10.0.0.0/8
{{< /highlight >}}


| Field | Type | Description | Value(s) |
|-------|------|-------------|----------|
|`listenAddresses` |[]AddrPort |The addresses and ports to listen on, at least one.<br><br>Use `[::]:9100` to listen on all addresses of the node. It serves both IPv6 and IPv4, and so does `0.0.0.0:9100`,<br>so neither can be combined with another address on the same port.<br>The port must be 1024 or higher, because the server runs without privileges.  | |
|`allowedSubnets` |[]Prefix |The subnets that may connect, at least one.<br><br>The node closes connections from other addresses without an answer.  | |






