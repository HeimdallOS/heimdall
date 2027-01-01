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
|`tls` |<a href="#NodeMetricsConfig.tls">NodeMetricsTLSConfig</a> |Serve the metrics over HTTPS. Without this section the node uses plain HTTP.<br><br>The machine CA signs the certificate of the node, and its only name is `metricsd`. Prometheus<br>needs the certificate of the machine CA in `ca_file`, and `server_name: metricsd`.  | |




## tls {#NodeMetricsConfig.tls}

NodeMetricsTLSConfig describes how the node serves its metrics over HTTPS.




| Field | Type | Description | Value(s) |
|-------|------|-------------|----------|
|`clientCA` |string |The CA certificates of the clients, PEM encoded. Only clients with a certificate from one of<br>them can read the metrics. Without it, clients need no certificate.<br><br>Use a separate CA, not the machine CA: a client certificate from the machine CA can also open<br>the API of the node.  | |








