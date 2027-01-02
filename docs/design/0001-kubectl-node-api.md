# Design 0001: manage nodes with kubectl, without talosctl

Status: proposed
Tracking: roadmap item 4

## Summary

Every task that a user does with `talosctl` today can be done with `kubectl`: reading node state, changing the machine configuration, upgrading, rebooting, resetting, reading logs and recovering etcd.
Nodes serve a Kubernetes-style API of their own, which works before a cluster exists and is aggregated into the cluster API once it does.
There is no plugin and no second CLI: the API is extended through the Kubernetes API Aggregation Layer, and plain `kubectl` and every tool built on the Kubernetes API (Argo CD, Flux, k9s, Lens) work with nodes as they are.
`talosctl` keeps working unchanged for compatibility with Talos, but nobody needs it.

## Why

Kubernetes users already know `kubectl`, its configuration, its RBAC and its tooling (GitOps, audit logs, `kubectl explain`, shell completion).
A second CLI with its own configuration file, its own certificates and its own permission model is one more thing to learn, secure and keep in sync.
It also means that node operations cannot be granted per user or per namespace the way everything else in the cluster is, and they do not appear in the Kubernetes audit log.

## Goals

- Parity: every `talosctl` command has a `kubectl` equivalent. Parity is measured against the feature inventory (`tests/inventory`) and published as a table; `talosctl` becomes optional only at 100 %.
- One API before and after the cluster exists: the same resources and verbs when a node is in maintenance mode and when it is part of a cluster.
- Kubernetes RBAC and audit for node operations once the cluster exists.
- Destructive operations are safe by construction: the server refuses a reset or wipe that is not confirmed or that would break etcd quorum, whatever client sends it.
- No change to the existing node API (apid and machined gRPC) and the machine configuration format.

## Non-goals

- Removing `talosctl` or changing its behaviour beyond the safety changes that apply to every client.
- Managing workloads: this is about the node and the operating system.

## Design

### API group and resources

The API group is `node.heimdallos.dev`, version `v1alpha1`.

Two kinds of resources:

1. **State, generated.** Each of the 242 COSI resource types that machined exposes (links, addresses, routes, disks, volumes, services, mounts, members, certificates and so on) is served read-only as a Kubernetes resource with the same name in plural form: `kubectl get links`, `kubectl get blockdevices`, `kubectl get services.node.heimdallos.dev`. The translation is generic: spec and status come from the COSI resource, and `watch` maps to the COSI watch. Adding a resource type to machined adds it to `kubectl` without code in the API server.
2. **Actions, written by hand.** Operations that change a node are resources too, so that they can be created, audited, retried and granted by RBAC:

| Resource | Replaces | What it does |
|---|---|---|
| `machineconfigs` | `apply-config`, `edit`, `patch`, `get mc` | the node's machine configuration; `kubectl apply`, `kubectl edit`, `kubectl patch` and `--dry-run=server` with a diff of what would change and whether a reboot is needed |
| `upgrades` | `upgrade`, `rollback` | an upgrade or rollback of the operating system; status shows the phase and the reason for a failure |
| `kubernetesupgrades` | `upgrade-k8s` | an upgrade of the control plane and kubelets |
| `reboots`, `shutdowns` | `reboot`, `shutdown` | with mode, a time limit for a graceful stop, and status with the step the node waits for |
| `resets` | `reset` | see "Safety" below |
| `wipes` | `wipe disk` | wipes the named disks; the same safety rules as `resets` |
| `bootstraps` | `gen secrets`, `gen config`, `bootstrap` | on the first node: generates the cluster secrets on the node, writes its configuration, bootstraps etcd and returns the admin kubeconfig in its status; refused if a cluster already exists |
| `jointickets` | `gen config` for further nodes, `apply-config` | a one-time ticket that a new node redeems to receive its configuration and join as a worker or a control plane |
| `etcdalarmsdisarm` | `etcd alarm disarm` | disarms all etcd alarms on the target control plane node |
| `etcdforfeits` | `etcd forfeit-leadership` | asks the local etcd member to give up leadership to another member |
| `etcdmembers`, `etcdsnapshots`, `etcdrecoveries` | `etcd members`, `etcd snapshot`, `bootstrap --recover-from` | etcd membership, snapshots to the client or to S3, recovery |
| `etcdremovals` | `etcd remove-member` | removes a member whose node is gone from the etcd cluster |
| `etcddefragments` | `etcd defrag` | releases the unused space in the etcd database of a node |
| `etcddowngrades` | `etcd downgrade` | validates, enables or cancels a downgrade of etcd |
| `nodeservices` with subresource `log` | `services`, `service`, `logs`, `restart` | system services, their state and logs; `kubectl logs` style streaming |
| `kernellogs` with subresource `log` | `dmesg` | kernel messages, streamed |
| `packetcaptures` with subresource `proxy` | `pcap` | a capture on an interface, streamed to the client |
| `files` (read-only) | `ls`, `cat`, `read`, `du` | files the node allows to read |
| `supportbundles` | `support` | a support bundle, without secrets |
| `images` | `image ls`, `image pull` | the image cache of the node |
| `diagnostics` with `proxy/ping`, `proxy/traceroute`, `proxy/resolve` | missing in Talos | network checks from the node |

The full mapping table is generated from the inventory and kept in `docs/kubectl-parity.md`.

### Where the API runs

- **On every node.** A new service, `nodeapi`, runs beside apid and serves `node.heimdallos.dev` on its own port over TLS, using the node's existing certificate authority for the Talos API. It talks to machined over the local socket and uses the same roles as the node API (`os:reader`, `os:operator`, `os:admin`). Before a cluster exists, `kubectl` talks to a node directly. A node in maintenance mode accepts a one-time token, shown on its console or read from the boot media, and returns a kubeconfig for its own API; the user then creates a `Bootstrap` on the first node and `JoinTicket` redemptions on the others. Secrets are generated on the node, so nothing has to be generated on a laptop. This is how a cluster is created without `talosctl`.
- **In the cluster.** Once a cluster exists, the control planes register an `APIService` for `node.heimdallos.dev`, backed by `nodeapi` on the control plane nodes. Requests name the target node with a label selector or a field (`kubectl get links -l node.heimdallos.dev/name=worker-3`); a list without one fans out to every node, the way `talosctl -n` with several nodes does today, and each object carries the node name in its name (`worker-3.eth0`) and in a label. The control plane forwards to the target node over apid's existing node-to-node proxy.
- **Permissions.** Kubernetes RBAC decides who may do what: `get` on `links` is a reader, `create` on `resets` is an administrator. The aggregated server reaches nodes with a node API certificate whose role matches the verb, never more. Every action appears in the Kubernetes audit log with the user who asked for it.
- If the Kubernetes API is down, a user falls back to talking to a node directly with the per-node kubeconfig, the same API.

### Safety of destructive operations

The server enforces the rules, so that a script, a GitOps tool or another client cannot skip them:

- A `Reset` or `Wipe` must carry `spec.confirmNodeName`, equal to the hostname of the node it is sent to. A request without it, or with another name, is refused with an error that names the node.
- On a control plane, the server checks etcd: a reset that would leave the cluster without quorum, or reset the last control plane of a cluster with workers, is refused unless `spec.allowQuorumLoss: true`; the error says how many members remain.
- The status of a reset lists exactly what was wiped.
- An `EtcdRecovery` needs `spec.confirmNodeName` as well, and a node that has no etcd data. It only works on a direct connection to the node: as long as kube-apiserver answers, etcd is running, and a recovery on one of its nodes would start a second cluster. The snapshot is uploaded first, to the subresource `snapshot` of `etcdrecoveries`.
- Server-side dry run (`kubectl create -f reset.yaml --dry-run=server`) returns what would be wiped and the etcd check without doing it.

Nothing on the client is needed for these rules. Tools that want an interactive prompt can show the server-side dry run and ask for the node name before they create the resource.

Logs of system services are the `log` subresource of `nodeservices`, read with `kubectl get --raw` or by any client that streams a subresource; for day-to-day work they are forwarded to the cluster's log system like any other logs. k9s and Lens show nodes, their services, disks and actions through the aggregated API, which replaces the console dashboard.

Streams are served under the subresources `log` and `proxy` only, for example `kernellogs/NODE/log?follow=true`, `packetcaptures/NODE/proxy?interface=eth0`, `etcdsnapshots/NODE/proxy` and `diagnostics/NODE/proxy/ping?target=192.0.2.1`. kube-apiserver ends every other request after 60 seconds, which cuts a followed log, a long capture or the snapshot of a large etcd in the middle. It also reads a parameter called `timeout` as the limit for the whole request. Both rules leave out the subresources `attach`, `exec`, `log`, `portforward` and `proxy`, and this list can't be extended from outside.

A capture leaves out the TCP port of nodeapi, because it would otherwise record itself, or another capture that runs at the same time. On a control plane node it can still contain the same data on its way from kube-apiserver to the user. A small `snapLen` keeps that part small.

## Retiring talosctl

`cmd/talosctl` is 215 files and about 30,000 lines of Go, 202 of them under MPL-2.0. HeimdallOS replaces it with a thin compatibility command, so that people keep the name and the habits they have:

1. Parity first. Before anything is removed, the API takes over generating secrets and configurations (`Bootstrap`, `JoinTicket`), and a developer tool in `hack/` takes over creating local test clusters in QEMU and Docker (`cluster create`, which our end-to-end tests use) and building images. Users do not need that tool.
2. Then the alias. A new `talosctl` under Apache-2.0 has no features of its own: it accepts the old commands and flags, sends each as the equivalent request to the node API, and prints the `kubectl` command that does the same. The translation table is generated from the feature inventory, so that every old command is either translated or rejected with an explanation.
3. Then removal. `cmd/talosctl` is deleted in the release after the alias ships, and the release notes say so.

Compatibility of the gRPC API is also tested on every release with the `talosctl` published by Sidero Labs, which keeps working with HeimdallOS nodes.

The gRPC node API and the Go client library in `pkg/machinery` stay: the Terraform provider, the Cluster API providers and Omni use them directly, not through `talosctl`.

During a migration from Talos, nodes that still run Talos do not serve `node.heimdallos.dev`. Users manage those nodes with the `talosctl` that ships with Talos until every node runs HeimdallOS.

## Compatibility

- The gRPC node API, apid, machined and the machine configuration do not change. `talosctl`, Terraform, Cluster API providers and Omni keep working.
- The safety rules in `nodeapi` apply only to requests through it. The gRPC `Reset` call keeps its current semantics for compatibility; `talosctl` adds a client-side prompt.

## Testing

- Every resource and action is listed in the inventory and has scenarios in `tests/scenarios/ux` and the area it belongs to; the parity table fails CI when a `talosctl` command has no `kubectl` equivalent and no explanation.
- End-to-end in QEMU: install, bootstrap, upgrade, reboot, reset and etcd recovery done only with `kubectl`, before and after the cluster exists; RBAC checks with users of each role; reset refused without confirmation and when it would break quorum.
- The `ux` checks of agent-proof on every command: help text, output, exit codes and error messages.

## Plan

1. `nodeapi` with the generated read-only resources, direct access before the cluster exists, and the kubeconfig generator.
2. `machineconfigs` with server-side dry run and diff; `bootstraps` and `jointickets`; `reboots`, `upgrades`, `resets` with the safety rules.
3. Aggregation into the cluster API, fan-out across nodes, RBAC mapping, audit.
4. The remaining actions until parity reaches 100 %.
5. Documentation written for `kubectl` first; `talosctl` documented as the compatible alternative.

## Prior art

kuberoot serves a node API in the group `node.kuberoot.dev` on every node, aggregated into the cluster API, and installs, joins, upgrades and backs up nodes through it without a separate CLI. This design follows it and keeps the Talos node API underneath for compatibility.
