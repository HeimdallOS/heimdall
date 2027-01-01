<!-- SPDX-License-Identifier: Apache-2.0 -->

# How HeimdallOS is tested

A HeimdallOS release goes into clusters that other people run in production, so we test it the way they will use it.
That means every feature of the operating system and of Kubernetes on top of it, on hardware and networks that look like a real data center, with failures injected while real workloads run, over days rather than minutes, and along the whole path from the first installation to an upgrade several versions later.
Unit tests and the short integration tests inherited from Talos remain, and the layers described here catch what they cannot: a node that does not come back after a power loss, an upgrade that loses data under load, or an error message that leaves the operator guessing.
Each run ends in a verdict with evidence, so the question "can we release this?" has an answer that anyone can check.

The list of scenarios is in [scenario-catalog.md](scenario-catalog.md), and the release process that uses the results is in [../process/releases.md](../process/releases.md).

## What we test: the feature inventory

The system has too many features to list from memory.
`make inventory` extracts them from the source tree into [`tests/inventory/inventory.yaml`](../../tests/inventory/inventory.yaml): the machine configuration documents and every field in them, the API services and methods, the `talosctl` commands and flags, the resource types, the controllers and the kernel arguments.
Today the file lists 103 configuration documents with 1,267 fields, 77 API methods, 129 commands with 915 flags, 228 resource types, 270 controllers and 34 kernel arguments.
The format is described in [tests/inventory/README.md](../../tests/inventory/README.md).

Every scenario names the inventory elements it exercises in its `covers:` field, and `make inventory-coverage` reports which elements no scenario touches.
The `inventory` workflow posts that report on every pull request.
For now a new field or command without a scenario produces a warning; once the first scenarios exist, it will fail the check.

Coverage has three dimensions: the feature, the environment it runs in, and the state of the cluster when it runs (freshly installed, upgraded, or recovering from a failure).
A bond that works on a fresh install and breaks after an upgrade is not covered until a scenario runs it in both states.

## Where we test: environment levels

Each scenario states the lowest level at which it makes sense.

| Level | Environment | What it adds | Where it runs |
|---|---|---|---|
| L0 | Unit tests and controller integration tests | Fast checks of logic | CI runners |
| L1 | A QEMU cluster that looks like hardware | BIOS and UEFI, Secure Boot with a software TPM, several disks of different types and sizes, disks left over from a previous operating system, several network cards, bonds in LACP and active-backup mode, VLANs, bridges, MTU 9000 and 1430, IPv4, IPv6 and dual stack, network boot, ISO and disk image boot | Our runners with KVM |
| L2 | A network that looks like a data center | Several L2 segments with routing between them, BGP peers, DHCP and static addresses, our own NTP and DNS servers, a proxy, an isolated network with a local registry, NAT between sites for KubeSpan | Our runners, with network namespaces and service containers |
| L3 | A site in a Cozystack cloud | KubeVirt virtual machines with real networking and storage, a cluster stretched over two sites with different latencies, clusters of 50 to 100 nodes | Cozystack clusters that the maintainers run |
| L4 | Physical hardware | Servers with IPMI or Redfish whose power is cut for real, various network cards and RAID controllers, Raspberry Pi 5, ARM servers, GPUs later | A lab of our own and partner servers |
| L5 | Early access | Edge builds run by community volunteers, with telemetry only where they opt in | The community |

Release runs use L1 to L3, and release candidates also run on L4 once the lab is in place.

## Failure injection

Failures are a layer that applies to any scenario, not a separate set of tests.
A scenario lists the faults it wants and when they fire, and a shared library applies them through the QEMU monitor, `tc` with netem, nftables, `dm-flakey` and `dm-delay`, and IPMI on real hardware.

The library covers seven groups of faults:

- **Power:** a hard power-off of one node, of several nodes, or of a whole site; power loss during an etcd write, during an upgrade, and during installation to disk.
- **Network:** a partition that leaves a minority and a majority, or that cuts off a site; packet loss, delay and reordering; a smaller MTU on the path; a bond member going down; a switch that drops traffic without signalling it; DNS, NTP, the registry, the discovery service or the Kubernetes API becoming unreachable.
- **Disks:** I/O errors, a slow disk, a full EPHEMERAL, STATE or etcd volume, a corrupted file system, a disk that disappears or is replaced.
- **Time:** the clock jumps forward or back, certificates expire (with accelerated time), a leap second.
- **Resources:** out of memory for system services or for pods, exhausted PIDs, inotify watches or conntrack entries.
- **Processes:** containerd, kubelet, etcd, apid or machined crash or hang; an NFS or RBD unmount hangs.
- **Human error:** a wrong configuration applied to a live cluster, a reset of the wrong node, an etcd member removed by hand, a second bootstrap, a configuration from another version, an upgrade that skips versions.

Every scenario with a fault defines invariants that are checked for the whole run, not only at the end.
By default these are: applications lose no data, etcd does not split, the Kubernetes API comes back within the stated time, no node enters a reboot loop, and a node the scenario did not touch does not reboot.

## Workloads: the cluster runs what users run

An empty cluster exercises almost nothing, so every long run carries a reference set of workloads:

- PostgreSQL through CloudNativePG with continuous writes and checksum verification, Redis, and Kafka with producer and consumer counts compared.
- Storage: Rook Ceph (RBD and CephFS), LINSTOR and DRBD through Piraeus, Longhorn, NFS and local-path, with snapshots and restores.
- Networking: Cilium with and without kube-proxy, Flannel and Calico; Ingress and the Gateway API; NetworkPolicy; LoadBalancer services through MetalLB and BGP.
- KubeVirt virtual machines that live-migrate while nodes are upgraded.
- Cozystack as a whole, because it is one of the most demanding consumers of the Kubernetes API, storage and networking.
- Load generators: k6 and wrk against applications, fio on disks, iperf between nodes, and mass creation and deletion of objects in the Kubernetes API.
- GPU drivers, a DRA driver, a training job and inference, once we have GPU hardware.

The run collects Prometheus metrics as artifacts: API latency, recovery time, memory used by system services, log growth and leaks.

## The lifecycle of a cluster

- **Installation** from an ISO, over the network, from a disk image and from a cloud image; on one disk and on several; over a disk with a previous operating system; in an isolated network; with `talosctl`, Terraform and Cluster API.
- **Scaling:** control plane nodes and workers added and removed, a node replaced by one with the same name and address, a worker turned into a control plane node.
- **Upgrades** of the system from the two previous minor versions, of Kubernetes through every supported version, of extensions and of the kernel; under load with running virtual machines and databases; staged over a large cluster; interrupted halfway; and rolled back.
- **Migration from Talos:** a cluster installed with Talos of the same version moves to HeimdallOS node by node and back, using anonymised configurations that users contribute.
- **Long runs:** seven days under load with a random failure every hour, which shows certificate rotation, etcd compaction, log growth and memory leaks.
- **Removal:** `reset` with each of its targets, and a reinstallation on the same disk.

## Security and compliance

Security testing has its own stand, which keeps a cluster of each supported release line running and attacks it with deterministic checks and an AI attacker agent.
Its design is [design 0003](https://github.com/HeimdallOS/heimdall/pull/41) and it is tracked in HeimdallOS/heimdall#40.
The scenarios below cover the rest: roles and certificate revocation on the node API, tampering with Secure Boot and the TPM, secrets at rest, image scanning and signature checks before a release.

Each minor release also publishes its compliance results: Kubernetes conformance on every supported Kubernetes version, the CIS benchmarks through kube-bench, the NSA and CISA hardening guide, DISA STIG and MITRE ATT&CK checks through Kubescape, and FIPS 140-3 builds.
Supply chain evidence comes with every artifact: an SBOM, Sigstore signatures and attestations, and later reproducible builds and VEX statements.
Regulations such as the EU Cyber Resilience Act, DORA, PCI DSS 4.0 and NIS2 apply to the operator rather than to an operating system.
For those we publish a mapping from each requirement to the HeimdallOS feature and the scenario that covers it, with evidence from the latest run, so that an operator can hand it to an auditor.
The work is tracked in HeimdallOS/heimdall#38.

## Compatibility

`talosctl` from Talos of the same version works with HeimdallOS, and a machine configuration written for Talos is accepted without changes.
A corpus of anonymised configurations from the community serves as a regression suite.
Tools that people already use with Talos keep working: the Terraform provider, Cluster API, talhelper and talm.

## Usability

AI agents with fixed roles, such as a newcomer, an on-call SRE and a UX reviewer, complete tasks using only the documentation and the output of the commands: install a cluster, upgrade it, find why a pod crashes, restore etcd, add a disk.
Their report records where they got stuck, which messages they could not understand and which documented steps were wrong.
Every problem they find becomes an issue and a regression scenario.

## How a scenario runs

A scenario is a file under [`tests/scenarios/`](../../tests/scenarios/).
It states its goal, the inventory elements it covers, the environment it needs (level, topology, hardware), the starting state, the steps, the faults, the invariants, the success criteria and the expected duration.
The scenario framework defines the exact format, and [tests/scenarios/example/README.md](../../tests/scenarios/example/README.md) describes the part that the coverage report reads.

The same scenario has two runners.
The deterministic runner is a Go test on a shared framework: cheap, repeatable, and the basis of the release decision.
The agent runner gives the scenario to an AI agent that carries it out as an operator would, investigates anything unexpected, and writes a verdict with an analysis.
It finds what a script does not look for and explains failures.
Every defect that either runner finds becomes a deterministic scenario, so that it cannot come back unnoticed.

A run ends with one of four verdicts: `PASS`, `FAIL`, `BLOCKED` (the scenario could not run) or `FLAKY`.
The verdict comes with its evidence: terminal recordings, node logs, resource dumps, metrics and the QEMU console.
Release verdicts are published on the release page.

## Schedule

| When | What runs |
|---|---|
| Every pull request | L0, and the short L1 scenarios for the areas that the changed paths touch |
| Every night | The full L1 and L2 set, with a sample of faults |
| Every Saturday | The integration tests that a pull request skips, on three control plane nodes |
| Every week, for the edge build | Everything from the nightly run, plus L3, migration from Talos, and a short pass of the agent roles |
| Every release candidate | Everything, plus the seven-day run, L4, the security checks and a full pass of the agent roles; a release ships only without a `FAIL` |

### What the integration tests do not cover

The integration tests inherited from Talos skip themselves when the cluster lacks what they need, and a skipped test does not make a run red.
The `e2e-qemu` workflow runs them in short mode on one control plane node and one worker.
The `e2e-full` workflow runs all of them every Saturday, on three control plane nodes and a worker with spare disks.
It does not block a pull request or the edge release, so a maintainer has to look at the result.

Neither run covers the following:

| Not tested | What is missing |
|---|---|
| SELinux in enforcing mode | A cluster in enforcing mode and the flag `-talos.enforcing` |
| Pods with SELinux categories or user namespaces | A machine configuration that switches them on |
| System extensions, among them btrfs and the NVIDIA drivers | Images with extensions; we do not build any ([#34](https://github.com/HeimdallOS/heimdall/issues/34)) |
| BGP, LLDP and KubeSpan | The options of `talosctl cluster create` that switch them on |
| Rotation of the etcd and Kubernetes CA | The flag `-talos.rotate-ca` |
| Secure Boot, TPM and booting from a UKI | UEFI, which does not start reliably on our runners |
| The image cache | An ISO or a disk image with a cache |
| Encrypted system volumes, system volumes on partitions of their own, and zswap | A machine configuration that sets them up |
| Booting from a RAID array, and virtiofs volumes | A cluster with such disks |
| Storage drivers: Longhorn, OpenEBS, Rook and NetApp | A cluster for each of them |
| AppArmor, IOMMU, IPMI and SideroLink | A cluster for each of them |
| Installation and upgrade from older versions (`provision` tests) | A job that runs them |
| Unit tests of the kernel (`make kernel-unit-tests`) and unit tests in FIPS mode | A job that runs them |

## Order of work

1. The inventory generator and the coverage report, so that the gap is visible from the first day; both are already on main.
2. The scenario framework: the format, a Go runner on top of `talosctl cluster create` with L1 and L2 topologies, the fault library, invariants and artifact collection.
3. The first scenarios in the areas with the highest risk: installation, upgrade and rollback, etcd, reboot and shutdown, disks and networking.
4. Reference workloads and the seven-day run.
5. The agent runner and the agent roles.
6. L3 on Cozystack clusters, then the L4 lab.
