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

- **On every node.** A new service, `nodeapi`, runs beside apid and serves `node.heimdallos.dev` on its own port over TLS, using the node's existing certificate authority for the Talos API. It talks to machined over the local socket and uses the same roles as the node API (`os:reader`, `os:operator`, `os:admin`). Before a cluster exists, `kubectl` talks to a node directly. A node in maintenance mode accepts a one-time token, shown on its console or read from the boot media, and returns a kubeconfig for its own API; the user then creates a `Bootstrap` on the first node and `JoinTicket` redemptions on the others. Secrets are generated on the node, so nothing has to be generated on a laptop. This is how a cluster is created without `talosctl`.
- **In the cluster.** Once a cluster exists, the control planes register an `APIService` for `node.heimdallos.dev`, backed by `nodeapi` on the control plane nodes. Requests name the target node with a label selector or a field (`kubectl get links -l node.heimdallos.dev/name=worker-3`); a list without one fans out to every node, the way `talosctl -n` with several nodes does today, and each object carries the node name in its name (`worker-3.eth0`) and in a label. The control plane forwards to the target node over apid's existing node-to-node proxy.
- **Permissions.** Kubernetes RBAC decides who may do what: `get` on `links` is a reader, `create` on `resets` is an administrator. The aggregated server reaches nodes with a node API certificate whose role matches the verb, never more. Every action appears in the Kubernetes audit log with the user who asked for it.
- If the Kubernetes API is down, a user falls back to talking to a node directly with the per-node kubeconfig, the same API.

### Safety of destructive operations

The server enforces the rules, so that a script, a GitOps tool or another client cannot skip them:

- A `Reset` or `Wipe` must carry `spec.confirmNodeName`, equal to the hostname of the node it is sent to. A request without it, or with another name, is refused with an error that names the node.
- On a control plane, the server checks etcd: a reset that would leave the cluster without quorum, or reset the last control plane of a cluster with workers, is refused unless `spec.allowQuorumLoss: true`; the error says how many members remain.
- The status of a reset lists exactly what was wiped.
- Server-side dry run (`kubectl create -f reset.yaml --dry-run=server`) returns what would be wiped and the etcd check without doing it.

Nothing on the client is needed for these rules. Tools that want an interactive prompt can show the server-side dry run and ask for the node name before they create the resource.

Logs of system services are the `log` subresource of `nodeservices`, read with `kubectl get --raw` or by any client that streams a subresource; for day-to-day work they are forwarded to the cluster's log system like any other logs. k9s and Lens show nodes, their services, disks and actions through the aggregated API, which replaces the console dashboard.

### Kubernetes upgrades

A `KubernetesUpgrade` upgrades the control plane components, kube-proxy, the kubelets and the bootstrap manifests of the whole cluster, which is what `talosctl upgrade-k8s` does. The object is cluster-scoped and is created with `kubectl create`:

```yaml
apiVersion: node.heimdallos.dev/v1alpha1
kind: KubernetesUpgrade
metadata:
  generateName: kubernetes-upgrade-
spec:
  toVersion: 1.38.1
```

The spec has the options of `talosctl upgrade-k8s`. `toVersion` is required. `fromVersion` is optional: when it is empty, the server detects the lowest version that kube-apiserver, kube-controller-manager, kube-scheduler and kube-proxy run, as talosctl does. `prePullImages` and `upgradeKubelet` are true when they are not set. `kubeletImage`, `apiServerImage`, `controllerManagerImage`, `schedulerImage` and `proxyImage` name image repositories without a tag and default to the images talosctl uses; the tag `v<toVersion>` is added to them. `endpoint` is the Kubernetes API endpoint the upgrade reaches the cluster through, as `talosctl upgrade-k8s --endpoint` sets it, in the form `[https://]host[:port]`; when it is empty, the upgrade uses the cluster endpoint of the machine configuration. `timeout` bounds the whole upgrade: one hour when it is not set, at most six hours, and the server writes the value it uses into the spec. A `toVersion` below the version the cluster runs, such as a release candidate of the release it runs, is refused unless `allowDowngrade` is true, so that a mistyped version does not take the cluster back; versions are compared as semver, and a version with build metadata (the part after `+`) is refused, because no image is tagged with it. `manifests` carries `force`, `noPrune`, `inventoryPolicy` (`MustMatch`, `AdoptIfNoInventory` or `AdoptAll`, `AdoptIfNoInventory` when not set) and `reconcileTimeout` (five minutes when not set, zero to skip the wait, always shorter than `timeout`). A field the API does not know is refused, as in every other action. The talosctl options `--with-docs` and `--with-examples` have no field: the server patches machine configurations without adding documentation or examples to them.

The server runs the upgrade with the same code as talosctl, `pkg/cluster/kubernetes.Upgrade`, so the checks, the order of the steps and the log lines are the same.

**Where it runs.** The control plane node that receives the request runs the upgrade in nodeapi, in the background, with a context of its own that ends after `spec.timeout`. The request returns at once with the phase `Accepted` and the name of the object; the `Node` column of `kubectl get kubernetesupgrades` names the node that runs it. A request through the cluster API is answered by the control plane whose kube-apiserver passed it on, and a request sent to a node directly is answered only by a control plane node; a worker refuses it. An upgrade that does not finish within `spec.timeout` ends as `Failed`, and the message says to create a new `KubernetesUpgrade` to continue: the new one detects the lowest version the cluster runs and goes on from there.

**Every control plane must run the release.** The kind works once every control plane node runs a release that serves it. Each control plane registers the cluster roles of the group with the rules its own release knows, so during a rolling upgrade of the operating system a node of the older release takes the rules for `kubernetesupgrades` away again each time it registers, and the permission to create one comes and goes. A create, the dry run included, therefore asks nodeapi on every other control plane node for its discovery document first and refuses the upgrade when a node does not list `kubernetesupgrades` with every verb of this release, or does not answer. It also compares the etcd members with the control plane Node objects, by the hostname each member reports, and refuses the upgrade while a member has no Node: that node runs the control plane, but the upgrade would leave it out and nodeapi could not ask it which release it runs. The message names the node. A dry run does not fail when a node does not answer or the etcd members cannot be listed: it keeps the phase `DryRun` and adds a warning to the message that the real upgrade would be refused now.

**How the upgrade reaches the nodes.** `pkg/cluster/kubernetes.Upgrade` needs a node API client that can address every node, to patch machine configurations and read resources, and a Kubernetes client. nodeapi on a control plane node already holds both kinds of credentials in memory, in the COSI state of the node:

- For the node API it connects to apid on the same node, `127.0.0.1:50000`, with the client certificate that apid uses to forward requests to other nodes (`secrets.API`, role `os:impersonator`), and sends the role `os:admin` with every call, as apid does when it forwards a request. apid then forwards the calls to the other nodes as it forwards any request. No new certificate is issued, so nodeapi needs no key of the machine CA, and the key it uses is the one it already reads to forward requests to nodeapi on other nodes.
- For Kubernetes it uses the admin kubeconfig of the node with the cluster endpoint (`secrets.Kubernetes`, `AdminKubeconfig`), or `spec.endpoint` when it is set, not the localhost one: the upgrade restarts kube-apiserver on this node, and through the cluster endpoint the upgrade can reach another kube-apiserver while this one restarts.

Neither the certificate nor the kubeconfig is written to disk or leaves the process. Only a user whom Kubernetes RBAC allows `create` on `kubernetesupgrades`, which the `node.heimdallos.dev:admin` cluster role grants, or a node API client with the role `os:admin` can start an upgrade. That is the same permission an `Upgrade` of the operating system needs, and with it a user can already change any node.

**Where the state is kept.** The Lease, the records and the Events described below are read and written through kube-apiserver on the same node, with the localhost admin kubeconfig, and through the cluster endpoint only when that kube-apiserver does not answer. So `kubectl get kubernetesupgrades` works while the cluster endpoint is down, and the run still writes its progress while the upgrade restarts kube-apiserver on its node. The upgrade itself uses the cluster endpoint, as described above.

**One upgrade at a time.** A real create takes the Lease `heimdallos-kubernetes-upgrade` in `kube-system` before it starts, with the name of the upgrade as its holder and a duration of five minutes. The run renews the Lease every 30 seconds and releases it when it ends. A create while another upgrade holds the Lease is refused with a Conflict that names the running upgrade.

The Lease fences the run as well as excluding others. Whether a Lease expired is judged by the clock of the node that reads it, as the leader election of client-go does: a node counts the Lease as expired only after it saw the Lease unchanged for the whole duration, so a clock that runs ahead or behind on another control plane cannot end a Lease that is renewed. The run, for its part, stops when no renewal succeeded for four minutes, one minute before any other node can count the Lease as expired, so that it no longer changes the cluster when another upgrade may start. On a cluster with one control plane node, which runs the upgrade, the run does not stop for that reason: no other node could take the Lease, and the renewals fail for as long as the upgrade restarts the only kube-apiserver, which `pkg/cluster/kubernetes` waits for up to five minutes. It also stops when the Lease was deleted, released or taken by another upgrade, and when the Lease carries a cancel request, with or without the name of the user; a renewal that finds a cancel request does not renew the Lease, so the Lease expires if the run does not stop. Each of these ends the upgrade as `Failed` with the reason. If the node or nodeapi stops during a run, nobody renews the Lease, and once it expired the next upgrade may take it. If someone deletes the Lease while an upgrade is in progress, its run may change the cluster until its next renewal, so a create that finds no Lease while a record says `Accepted` or `Running` creates the Lease again for that upgrade and is refused with 503, asking to wait five minutes: a run that still goes on keeps the Lease, and a run that ended leaves it to expire, after which the next create takes it. The node that creates the Lease again counts the five minutes from that moment. A new upgrade writes an interruption into the record of an ended upgrade only while that record still says it is in progress, read again after any conflicting write, so a result the run wrote late is never overwritten.

**Canceling.** `kubectl delete kubernetesupgrade <name>` cancels a running upgrade. The node that receives the request stops the run at once when the run is its own; otherwise it writes the request into annotations of the Lease, reading the Lease again when a renewal wrote it in between, and the run finds the request when it renews the Lease, within 30 seconds. The run then ends as `Failed` with the message `canceled by <user>`, which says that the steps done before stay done and that a new `KubernetesUpgrade` continues, and releases the Lease. The object stays, so that its log can still be read. The answer to the delete has the status 202 and no UID in its details, so `kubectl delete` prints `deleted` and returns without waiting for the object to disappear, which it would do with a watch this API does not serve. Deleting an upgrade that ended deletes its record. RBAC grants `delete` on `kubernetesupgrades` in the `node.heimdallos.dev:admin` cluster role only, and a node API client needs the role `os:admin`.

**Stopping nodeapi.** When nodeapi stops, for example on a reboot or a restart of the service, it stops the run, writes the phase `Failed` with the message `nodeapi stopped during the upgrade; create a new KubernetesUpgrade to continue` and releases the Lease before it exits, within 30 seconds; the nodeapi service waits that long before it kills the process. At the end of every run the result is written and the Lease is released, each with its own deadline, so that a failed write leaves time for the release. If the result cannot be written into the record, the run keeps it in annotations of the Lease when it releases it, and readers report it from there with a note that the record misses it and that the log of the nodeapi service on the node, `nodeservice <node>.nodeapi`, holds the full log. The next upgrade writes such a result into the record before it takes the Lease, because taking the Lease clears the annotations; if that write fails, the new upgrade is refused and the result stays on the Lease. If even the release fails, the Lease expires, and readers report the upgrade as interrupted, naming the node whose nodeapi log holds what happened.

**Progress and status.** Each upgrade has a ConfigMap `heimdallos-kubernetes-upgrade-<name>` in `kube-system`, labelled `node.heimdallos.dev/kubernetes-upgrade=<name>` and `app.kubernetes.io/managed-by=heimdall-nodeapi`, which holds the spec, the status and the last 1000 lines of the log. Any control plane can read it, it survives a restart of nodeapi, and it keeps the history of upgrades, which the Lease cannot: a Lease names only the current holder, and its annotations would hold one upgrade at a time. `kubectl get kubernetesupgrades` lists the ConfigMaps that carry both labels; a ConfigMap that does not decode is left out of the list and logged, so that one damaged record does not hide the others. kube-system keeps the last 20 upgrades: when an upgrade starts, the oldest records beyond that number are deleted, but never one whose status says it runs. The status shows the phase (`Accepted`, `Running`, `Succeeded` or `Failed`), `fromVersion`, `toVersion`, the current step (the last log line), the start and finish times, the control plane and worker nodes and, for a failed run, the error. An upgrade whose status says `Running` while the Lease no longer names it was interrupted, and the server reports it as `Failed` with that reason. A reader reads the Lease before the records: a run writes its result and only then releases the Lease, so a reader that finds the Lease released then finds the result in the record, and an upgrade that has just ended is never reported as interrupted. The log is the `log` subresource, read with `kubectl get --raw /apis/node.heimdallos.dev/v1alpha1/kubernetesupgrades/<name>/log?tailLines=20`; it is not streamed. `status.logLines` counts every line the upgrade logged, including those the record no longer keeps, and `sinceLine` and `untilLine` ask the log subresource for the lines between two counts, so a client that remembers how many lines it printed reads each line once. The log is also written to the log of the nodeapi service of the node that runs the upgrade.

**No diffs in the log.** `pkg/cluster/kubernetes` logs the whole diff of every manifest object the sync creates, changes or deletes, and a diff of a Secret, such as a recreated bootstrap token or a Secret in an inline manifest, holds its data. The record is readable by every holder of `node.heimdallos.dev:reader`, so nodeapi keeps no diff anywhere: not in the record, the `log` subresource, the status of a dry run or the log of the nodeapi service. Each diff is replaced by one line saying that it was left out, after the line that already names the action and the object, such as `< created v1/Secret/kube-system/bootstrap-token-abcdef`, which is all the status needs. Leaving out every diff, rather than only those of Secrets, does not depend on recognising the kind of an object in text meant for people. `talosctl upgrade-k8s --dry-run` with the full talosctl still shows the diffs to the person who runs it.

**Events.** The run writes a Kubernetes Event in `kube-system` when it starts (`KubernetesUpgradeRunning`), succeeds (`KubernetesUpgradeSucceeded`) and fails (`KubernetesUpgradeFailed`, of type `Warning`), with the upgrade as the involved object and the message of the status, so that alerts on Events see an upgrade start and end.

**Server-side dry run.** `kubectl create --dry-run=server` checks the spec, detects the version, checks the upgrade path and that no other upgrade holds the Lease, and then runs `pkg/cluster/kubernetes.Upgrade` with `DryRun` set and image pre-pulling turned off, because pulling images changes the nodes and takes long. The dry run reads every node and diffs the manifests without changing anything; it keeps its last 200 log lines. When it finishes within 30 seconds, the answer has the phase `DryRun` and its log lines in `status.log`. When it does not, the answer has the phase `DryRunIncomplete`, so that it cannot be taken for a dry run that passed, with the plan (the version path, the nodes and the images), the log lines it wrote so far, and a message that names the checks that did not run. A dry run that fails, for example because the cluster still uses an API that the new version removes, returns the error.

**The thin talosctl.** `talosctl upgrade-k8s` ran the upgrade itself, printed its steps and exited with an error when the upgrade failed, and scripts rely on that. The thin talosctl keeps it: after `kubectl create` it reads the object and its `log` subresource every five seconds with `kubectl get --raw`, prints the log lines between the count it printed and `status.logLines`, and exits with an error when the phase is `Failed`. A failed read of the log does not hide the phase. Reads that fail while kube-apiserver restarts are tried again, but three answers in a row of NotFound, Forbidden or Unauthorized end the wait with an error. It prints these kubectl commands before it runs them, and it stops waiting after `spec.timeout` and ten more minutes. With `--dry-run` it exits with an error for `DryRunIncomplete`. `--endpoint` becomes `spec.endpoint`.

The status is read by polling: like the other resources of `v1alpha1`, `kubernetesupgrades` does not serve `watch`.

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
