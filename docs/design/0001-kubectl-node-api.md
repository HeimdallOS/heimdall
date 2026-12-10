# Design 0001: manage nodes with kubectl, without talosctl

Status: proposed
Tracking: roadmap item 4

## Summary

Every task that a user does with `talosctl` today can be done with `kubectl`: reading node state, changing the machine configuration, upgrading, rebooting, resetting, reading logs and recovering etcd.
Nodes serve a Kubernetes-style API of their own, which works before a cluster exists and is aggregated into the cluster API once it does.
A `kubectl heimdall` plugin covers the few tasks that are not resource operations, such as streaming logs from many nodes or opening the dashboard.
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
| `bootstraps` | `bootstrap` | bootstraps etcd; refused if a cluster already exists |
| `etcdmembers`, `etcdsnapshots`, `etcdrecoveries` | `etcd members`, `etcd snapshot`, `etcd remove-member`, `bootstrap --recover-from` | etcd membership, snapshots to the client or to S3, recovery |
| `nodeservices` with subresource `log` | `services`, `service`, `logs`, `restart` | system services, their state and logs; `kubectl logs` style streaming |
| `kernellogs` | `dmesg` | kernel messages, streamed |
| `packetcaptures` | `pcap` | a capture on an interface, streamed to the client |
| `files` (read-only) | `ls`, `cat`, `read`, `du` | files the node allows to read |
| `supportbundles` | `support` | a support bundle, without secrets |
| `images` | `image ls`, `image pull` | the image cache of the node |
| `diagnostics` with subresources `ping`, `traceroute`, `resolve` | missing in Talos | network checks from the node |

The full mapping table is generated from the inventory and kept in `docs/kubectl-parity.md`.

### Where the API runs

- **On every node.** A new service, `nodeapi`, runs beside apid and serves `node.heimdallos.dev` on its own port over TLS, using the node's existing certificate authority for the Talos API. It talks to machined over the local socket and uses the same roles as the node API (`os:reader`, `os:operator`, `os:admin`). Before a cluster exists, `kubectl` talks to a node directly with a kubeconfig that the configuration generator writes next to `talosconfig`, from the same client certificate. This is how a node is installed and bootstrapped without `talosctl`.
- **In the cluster.** Once a cluster exists, the control planes register an `APIService` for `node.heimdallos.dev`, backed by `nodeapi` on the control plane nodes. Requests name the target node with a label selector or a field (`kubectl get links -l node.heimdallos.dev/name=worker-3`, or the plugin's `--node`); a list without one fans out to every node, the way `talosctl -n` with several nodes does today, and each object carries the node name in its name (`worker-3.eth0`) and in a label. The control plane forwards to the target node over apid's existing node-to-node proxy.
- **Permissions.** Kubernetes RBAC decides who may do what: `get` on `links` is a reader, `create` on `resets` is an administrator. The aggregated server reaches nodes with a node API certificate whose role matches the verb, never more. Every action appears in the Kubernetes audit log with the user who asked for it.
- If the Kubernetes API is down, a user falls back to talking to a node directly with the per-node kubeconfig, the same API.

### Safety of destructive operations

The server enforces the rules, so that a script, a GitOps tool or another client cannot skip them:

- A `Reset` or `Wipe` must carry `spec.confirmNodeName`, equal to the hostname of the node it is sent to. A request without it, or with another name, is refused with an error that names the node.
- On a control plane, the server checks etcd: a reset that would leave the cluster without quorum, or reset the last control plane of a cluster with workers, is refused unless `spec.allowQuorumLoss: true`; the error says how many members remain.
- The status of a reset lists exactly what was wiped.
- Server-side dry run (`kubectl create -f reset.yaml --dry-run=server`) returns what would be wiped and the etcd check without doing it.

The plugin adds the interactive layer on top: `kubectl heimdall reset worker-3` prints the node, its role, its etcd membership, what will be wiped and what happens after, and asks the user to type the node name. Without a terminal it requires `--yes`. `talosctl reset` gets the same prompt on the client side (separate pull request).

### The plugin

`kubectl-heimdall` is a single binary installed with krew or from the release page. It contains no logic that the API lacks; it only makes common tasks short:

- `kubectl heimdall init`: finds nodes in maintenance mode, generates the configuration, applies it, bootstraps and writes the kubeconfig (see roadmap item 6).
- `kubectl heimdall reset|wipe|reboot|upgrade <node>`: creates the action resource with the confirmation and shows its progress.
- `kubectl heimdall logs <service> [--node ...]`: streams logs from several nodes at once.
- `kubectl heimdall dashboard`: the console dashboard, reading the same API.
- `kubectl heimdall config generate|patch|diff`: the configuration generator from `talosctl gen config`, writing a kubeconfig for the node API as well.

## Retiring talosctl

`cmd/talosctl` is 215 files and about 30,000 lines of Go, 202 of them under MPL-2.0. Once `kubectl` reaches parity, `talosctl` becomes a thin compatibility command under Apache-2.0, and the old code is deleted:

1. Parity first. Before anything is removed, `kubectl heimdall` takes over what `talosctl` does besides managing nodes: generating configurations and secrets (`gen config`, `gen secrets`), creating local test clusters in QEMU and Docker (`cluster create`, which our end-to-end tests use), and building images.
2. Then the alias. The new `talosctl` accepts the old commands and flags, translates each into the `kubectl heimdall` call or API request that does the same, and prints the command to use instead. The translation table is generated from the inventory, so that every old command is either translated or rejected with an explanation.
3. Then removal. `cmd/talosctl` is deleted in the release after the alias ships, and the release notes say so.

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
2. `machineconfigs` with server-side dry run and diff; `reboots`, `upgrades`, `resets` with the safety rules.
3. Aggregation into the cluster API, fan-out across nodes, RBAC mapping, audit.
4. The remaining actions until parity reaches 100 %; the `kubectl heimdall` plugin.
5. Documentation written for `kubectl` first; `talosctl` documented as the compatible alternative.

## Prior art

kuberoot serves a node API in the group `node.kuberoot.dev` on every node, aggregated into the cluster API, and installs, joins, upgrades and backs up nodes through it without a separate CLI. This design follows it and keeps the Talos node API underneath for compatibility.
