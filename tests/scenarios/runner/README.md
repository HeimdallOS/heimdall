# Scenario runner

The runner executes the scenarios in `tests/scenarios` on a live cluster and writes a verdict for each of them. A scenario describes a whole operator task, such as an upgrade or the loss of a control plane node, together with the faults injected while it runs and the conditions that must hold throughout. Unit and integration tests show that the code does what it was written to do; a scenario shows that a cluster survives what happens to clusters in production.

The nightly workflow `.github/workflows/heimdall-scenarios.yaml` runs every scenario whose schedule lists `nightly`, one scenario per job on our KVM runners. Pull requests select at most two scenarios by changed paths. A manual run takes a regular expression over scenario IDs. Nightly runs exclude entries in `tests/scenarios/quarantine.yaml` and report them as not run with a tracking issue; an explicit manual pattern can reproduce them. Jobs run one at a time.

## What a run does

1. The runner creates a QEMU cluster with `talosctl cluster create` from published HeimdallOS images, booting the nodes with SeaBIOS (`--with-uefi=false`), because OVMF often hangs on our runners, which are themselves virtual machines. With `-attach` it uses an existing cluster instead.
2. It deploys the reference workloads the scenario asks for, in a namespace of its own:
   - `counter` is a stateful counter on a persistent volume. The pod writes each value to disk and flushes it before it publishes the value over HTTP, so a value lower than one the runner has already read means that acknowledged data was lost.
   - `web` is a stateless HTTP service with three replicas behind a NodePort service.
   - `echo` is an HTTP service pinned to one node; the runner requests it through the control plane nodes, so the request crosses the network to that node.
   - `etcd-writer` creates a ConfigMap with a 1 KiB payload five times a second through the control plane APIs and remembers every write the API acknowledged. It retries the same object on another control plane when one API fails, so an old connection in the QEMU TCP proxy does not count as an etcd outage.
3. While the steps run, the runner probes the cluster: `/readyz` of the API servers every second, the HTTP services every second, the counter every two seconds, and the boot ID and machine configuration version of every node every ten seconds.
4. It runs the steps, then the success checks, watches the cluster for three more minutes and evaluates the invariants.
5. It saves the state of the cluster and the node logs, removes the cluster or, on an attached cluster, only what it created, and writes the verdict.

The whole session is recorded in `recording.cast` (asciicast v2), with every command shown as an operator would type it. `asciinema play recording.cast` replays it and `agg recording.cast recording.gif` turns it into a GIF. Commands that print secrets, such as the machine configuration, are marked `hide-output` and appear without their output.

## The scenario file

```yaml
id: etcd.member-loss                  # area.name, also the file path: tests/scenarios/etcd/member-loss.yaml
title: Lose the control plane node that leads etcd and bring it back
covers: [api.machine.MachineService.EtcdStatus, controller.etcd.*]   # inventory IDs, see tests/inventory
level: L1
topology: ha-3cp-3w                   # single, ha-3cp, ha-3cp-1w or ha-3cp-3w
attachable: true                      # may run on a cluster the runner did not create
setup:
  version: latest                     # latest, previous or a tag
  workloads: [counter, web, etcd-writer, {name: echo, node: worker-3}]
  kubespan: false
  patches: []                         # machine configuration patches for every node
  faults: []                          # faults set up before the cluster boots
faults:
  - id: kill-leader
    type: power.kill-node
    targets: [etcd-leader]
steps:
  - do: inject
    fault: kill-leader
  - do: expect-etcd
    count: 2
    timeout: 3m
invariants:
  - api.available >= 98%
duration: 60m
schedule: [nightly, rc, stand]
```

A node is named by its alias (`cp-1`, `worker-2`), its host name or its address, or by a group resolved when the step runs: `controlplanes`, `workers`, `all`, `etcd-leader`, `etcd-followers`.

### Steps

| Action | What it does |
|---|---|
| `talosctl`, `kubectl` | Runs the command with `args`; for talosctl, `nodes` become `-e` and `-n`. `expect: failure` requires the command to fail; `output-contains` and `output-not-contains` check its output. Arguments may use `{{ip "cp-1"}}`, `{{name "worker-1"}}`, `{{image "latest"}}`, `{{out "file"}}`, `{{namespace}}` and `{{patch}}`, the path of the step's `patch` written to a file |
| `upgrade`, `rollback`, `reboot` | Upgrades, rolls back or reboots `nodes` one at a time and waits until each runs the expected `version` and is Ready |
| `inject`, `revert` | Applies or removes a fault. A fault with a `duration` is removed automatically after it |
| `wait` | Waits for `duration` |
| `wait-healthy` | Runs `talosctl health`, waits for all nodes and workloads to be ready |
| `expect-api`, `expect-etcd`, `expect-node`, `expect-service`, `expect-version` | Waits until the Kubernetes API is up or down, etcd has `count` healthy members and one leader, a node is `ready` or `not-ready`, a service of the node API is in `state`, or the nodes run `version` |
| `expect-etcd-phase` | Waits for the etcd membership resource to reach `state`, including `joining` before the service starts |
| `etcd-snapshot` | Takes an etcd snapshot into the output directory and remembers which writes it holds |
| `wipe-disk` | Replaces the system disk of a switched-off QEMU node with an empty one |
| `outage-begin`, `outage-end` | Marks an outage of the `probes` the scenario expects, such as the API during a loss of etcd quorum; the availability invariants skip it |
| `expect-kubespan-peers`, `expect-fault-hits`, `expect-workload` | Checks that a node has `count` KubeSpan peers up, that a network fault dropped packets, or that a workload answers |

### Faults

| Type | How it is injected |
|---|---|
| `power.kill-node` | The power API of the QEMU launcher switches the machine off without warning, and on again when reverted |
| `net.partition` | nftables rules in the bridge family drop all traffic between `targets` and `peers` on the cluster bridge |
| `net.inbound-blocked` | A stateful nftables rule drops connections that `peers` open towards `targets`, as NAT would; answers to connections the targets open still pass |
| `net.delay`, `net.loss` | `tc netem` on the tap device of each target |
| `disk.full` | A privileged pod fills `/var` (the EPHEMERAL volume) of each target until `leave-mib` MiB are left; reverting deletes the file |
| `time.skew` | A privileged pod moves the clock of each target by `offset` |
| `proc.crash` | A privileged pod kills `process` on each target with SIGKILL |

Faults that act on the QEMU machines or the bridge need a cluster the runner created, or an attach file that names the QEMU state of the cluster.

### Invariants

Every scenario checks `nodes.untouched-no-reboot` (a node no step acted on never booted again), `nodes.no-reboot-loop`, `workloads.no-data-loss` (the counter never went back and every acknowledged write of the etcd-writer is still there, except those a restore from a snapshot was expected to drop) and `logs.no-panics`. A scenario adds `api.available`, `web.available`, `counter.available` or `echo.available` with a minimum share of successful probes outside the expected outages, and `etcd.writes-max-gap` with the longest time without an acknowledged write.

For KubeSpan, set `HEIMDALL_SCENARIO_DISCOVERY_ENDPOINT` to a discovery service inside the test network. CI starts a digest-pinned HeimdallOS discovery container and removes it during cleanup. The legacy Kubernetes discovery registry is not used.

## Running it by hand

```bash
go build -o _out/scenario-runner ./tests/scenarios/runner
_out/scenario-runner validate tests/scenarios
sudo _out/scenario-runner run -scenario tests/scenarios/etcd/member-loss.yaml \
  -talosctl "$PWD/_out/talosctl-linux-amd64" -cni-bundle "$PWD/_out/talosctl-cni-bundle-amd64.tar.gz" \
  -artifacts _out/scenario-artifacts -registry 172.20.10.1:5006 -installer 172.20.10.1:5006/heimdallos/installer \
  -version-latest v1.15.0-dev.8 -version-previous v1.15.0-dev.7 -commit "$(git rev-parse HEAD)"
```

`-artifacts` holds `<tag>/vmlinuz-amd64` and `<tag>/initramfs-amd64.xz` for each version; the workflow extracts them from the installer images.

## Long-lived clusters

On a stand that runs for weeks, scenarios run next to other actors, such as the red-team agents of `docs/design/0003-security-stand.md`. An attach file describes the cluster:

```yaml
talosconfig: /etc/heimdall-stand/talosconfig
kubeconfig: /etc/heimdall-stand/kubeconfig
qemu:                      # optional: enables power and network faults
  state: /var/lib/heimdall-stand/clusters
  name: stand
nodes:                     # optional when qemu is given
  - {ip: 10.5.0.2, role: controlplane}
  - {ip: 10.5.0.5, role: worker}
```

The `stand.json` that `tests/redteam/stand/up.sh` writes works as an attach file as it is: the runner takes the credentials from `creds/` and the QEMU state from `clusters/` next to it. A scenario whose topology needs more nodes than the attached cluster has is reported as not run.

`runner run -attach stand.yaml -scenario ...` runs one scenario, and `runner loop -attach stand.yaml -scenarios tests/scenarios -pause 10m` picks attachable scenarios at random until it is stopped. Each run works in a namespace of its own and takes the Lease `default/heimdall-scenario-lock`, so two scenario runs never inject faults into the stand at once. The red team does not take the Lease. Instead, the runner records what other actors do during a run: reboots of nodes no step touched, machine configuration changes no step made, and warning events outside its namespace. They appear as `concurrent_activity` in `details.json`, next to each invariant, and in the notes of the verdict, so that a reader can tell a failure of the product from interference.

## Verdicts and coverage

Each run writes, in its own directory:

- `verdict.json`, a report with one scenario in the format of [heimdallos.github.io/reports](https://github.com/HeimdallOS/heimdallos.github.io/blob/main/reports/schema.json). The site shows `pass`, `fail` or `not-run`; a run that could not test the product, for example because a scenario that installs its own cluster was given an attached one, is `not-run`, with the reason in its notes.
- `details.json`, with every step, check and invariant, the probe statistics, the expected outages, the boots of every node, the timeline and the concurrent activity.
- `recording.cast`, the node logs (`cluster-logs.tar.gz`, `support.zip`) and the state of the cluster at the end.

`runner merge` combines the verdicts of a workflow run into one report. Its coverage separates two measures. `verified_live` counts the inventory elements named in `covers:` of scenarios that passed on a live cluster in this run. `covered_by_tests`, the share that unit and integration tests exercise, is not measured by the scenario workflow and is left out of its report.
