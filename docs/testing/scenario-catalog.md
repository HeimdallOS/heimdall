<!-- SPDX-License-Identifier: Apache-2.0 -->

# Scenario catalog

This catalog lists the scenarios that the [test strategy](strategy.md) calls for, grouped by area.
Each entry becomes a file under [`tests/scenarios/`](../../tests/scenarios/) when someone writes it, and the file names the inventory elements it covers, so the coverage report shows what is left.
If you want to contribute a scenario, pick one from this list, check that nobody has an open pull request for it, and follow the `writing-a-scenario` procedure in [HeimdallOS/skills](https://github.com/HeimdallOS/skills).

## What a scenario describes

The scenario framework defines the file format; [tests/scenarios/example/README.md](../../tests/scenarios/example/README.md) describes the `covers:` field that the coverage report reads.
Whatever the final syntax, a scenario answers the same questions, and this example shows them for an upgrade under load:

```yaml
id: upgrade.minor-under-load
title: Upgrade the system to the next minor version under load
covers:
  - api.machine.MachineService.Upgrade
  - talosctl.upgrade*
  - config.v1alpha1.machine.install.*
level: L1                # the lowest environment level where it makes sense
topology: ha-3cp-3w      # from the topology table below
setup:                   # the state before the first step
  version: N-1
  workloads: [postgres-integrity, kafka-count, kubevirt-vm]
steps:                   # in the terms a user would use
  - upgrade the nodes one by one, control plane nodes first
  - upgrade Kubernetes
faults: []               # from the fault library, with the moment each one fires
invariants:              # checked for the whole run
  - workloads.no-data-loss
  - etcd.quorum-kept
  - api.available >= 99%
  - nodes.no-reboot-loop
success:                 # checked at the end
  - every node runs version N and is Ready
  - the conformance smoke test passes
evidence: [asciinema, node-logs, resources-dump, metrics]
duration: 90m
schedule: [rc, weekly]
```

Some invariants apply to every scenario without being listed: a node that the scenario did not touch does not reboot, no node is in a reboot loop, etcd does not split, system services do not restart in a loop, the logs contain no panics, and workloads lose no data.

## Topologies

| ID | Nodes | Level |
|---|---|---|
| `single` | One node that is both control plane and worker | L1 |
| `ha-3cp` | Three control plane nodes | L1 |
| `ha-3cp-3w` | Three control plane nodes and three workers | L1 |
| `hw-mixed` | Three control plane nodes and five workers with different hardware: one, two or six disks (virtio, NVMe, SATA), one, two or four network cards, BIOS and UEFI, with and without a TPM | L1 |
| `dc-net` | `ha-3cp-3w` in two L2 segments with a router, BGP peers, our own DNS and NTP, a VLAN trunk | L2 |
| `airgap` | `dc-net` without outside access, with a local registry and a proxy | L2 |
| `stretch` | Two sites and a witness, with 5 to 30 ms of latency between the sites | L2 or L3 |
| `scale-50`, `scale-100` | Three control plane nodes and 47 or 97 workers | L3 |
| `metal` | Physical servers with IPMI | L4 |
| `arm` | Raspberry Pi 5 and an ARM server | L4 |

## Reference workloads

| ID | What it runs and checks |
|---|---|
| `postgres-integrity` | PostgreSQL through CloudNativePG with continuous writes and checksum verification |
| `kafka-count` | A producer and a consumer whose message counts are compared |
| `redis` | Redis with replication |
| `web-k6` | HTTP load through Ingress or the Gateway API |
| `ceph-rbd`, `cephfs` | Rook Ceph volumes with fio and data verification |
| `linstor-drbd` | LINSTOR and DRBD through Piraeus |
| `longhorn`, `nfs` | Longhorn and NFS volumes |
| `kubevirt-vm` | A virtual machine with live migration and a disk check inside the guest |
| `cozystack` | The whole Cozystack platform with a tenant and applications |
| `api-churn` | Mass creation and deletion of objects in the Kubernetes API |
| `gpu-train`, `gpu-infer` | A training job and an inference service on GPUs (L4) |

## Fault library

| Group | Faults |
|---|---|
| Power | `power.kill-node`, `power.kill-quorum`, `power.kill-site`, `power.during-etcd-write`, `power.during-upgrade`, `power.during-install` |
| Network | `net.partition` (minority, majority or site), `net.loss`, `net.delay`, `net.reorder`, `net.mtu-drop`, `net.bond-member-down`, `net.dns-down`, `net.ntp-down`, `net.registry-down`, `net.discovery-down`, `net.k8s-api-down` |
| Disks | `disk.io-errors`, `disk.slow`, `disk.full` (EPHEMERAL, STATE or etcd), `disk.corrupt-fs`, `disk.remove`, `disk.replace` |
| Time | `time.skew` (forward or back), `time.cert-expiry` |
| Resources | `res.oom` (system services or pods), `res.pid-exhaust`, `res.inotify-exhaust`, `res.conntrack-exhaust` |
| Processes | `proc.crash` and `proc.hang` for containerd, kubelet, etcd, apid, machined and trustd; `mount.hang` for NFS and RBD |
| Human error | `human.bad-config`, `human.reset-wrong-node`, `human.etcd-member-remove`, `human.double-bootstrap`, `human.skip-version-upgrade` |

## Scenarios by area

### Installation

| ID | What it checks |
|---|---|
| `install.iso-single-disk` | Boot from the ISO, install to one disk: nodes wait in maintenance mode, take a configuration, bootstrap, and the user gets a kubeconfig |
| `install.pxe` | Network boot through iPXE, with the configuration URL taken from the kernel arguments and the machine UUID |
| `install.disk-image` | Raw and qcow2 disk images, and cloud images |
| `install.over-old-os` | A disk with remains of Linux, Windows, LVM or RAID: the disk selector picks the right disk, and nothing is erased without being named |
| `install.disk-selectors` | The system disk chosen by model, size, serial number or type; a clear error when no disk matches |
| `install.multi-disk-layout` | EPHEMERAL on its own disk, user volumes, RAID for the boot disk |
| `install.bios-and-uefi` | Both firmware modes, with Secure Boot off and on |
| `install.secureboot-tpm` | Unified kernel images, key enrollment, disk encryption bound to the TPM, PCR checks |
| `install.airgap` | No internet access, a local registry and our own Image Factory |
| `install.heimdall-init` | One command finds the nodes, assigns roles, writes the configuration and bootstraps the cluster |
| `install.terraform`, `install.capi` | Installation through the Terraform provider and through Cluster API |
| `install.zero-touch` | Twenty servers with different hardware on a network with a provisioning service: each appears as a `Machine`, receives a role from the rules and joins the cluster without manual steps |
| `install.zero-touch-tpm` | Identification by the TPM endorsement key, attestation, a configuration encrypted for the TPM; a server with a replaced boot loader and a server without a TPM do not join without approval |
| `install.bad-inputs` | A wrong endpoint, a VIP already in use, a disk with data, an unsupported Kubernetes version: each fails before anything is applied, with a clear message |

### Cluster and control plane

| ID | What it checks |
|---|---|
| `cluster.bootstrap-once` | A second bootstrap does not damage etcd and returns a clear error |
| `cluster.vip-failover` | The virtual IP moves when its node fails; the time it takes is recorded |
| `cluster.kubeprism` | The Kubernetes API stays reachable through KubePrism when one control plane node fails |
| `cluster.scale-cp` | From one to three to five control plane nodes and back to three; a node replaced by one with the same name and address |
| `cluster.scale-workers` | Ten workers added and removed under load |
| `cluster.worker-to-cp` | A worker turned into a control plane node |
| `cluster.cert-rotation` | Kubernetes and node API certificates rotate, and expiry is handled (with accelerated time) |
| `cluster.admission-and-psa` | Pod Security `restricted` by default, and the API audit log |
| `cluster.discovery-kubespan` | Our discovery service lists the members, KubeSpan works through NAT between sites, and the cluster keeps working when discovery is down |

### etcd

| ID | What it checks |
|---|---|
| `etcd.member-loss` | One of three nodes is lost and recovered |
| `etcd.quorum-loss` | Two of three nodes are lost, and the cluster is restored from a snapshot |
| `etcd.backup-restore-s3` | Scheduled backups to S3 and a restore during installation, with the recovery time and the data lost measured |
| `etcd.disk-full` | The etcd volume fills up, an alert fires, and etcd recovers after cleanup |
| `etcd.defrag-compaction` | After a week of work the database size stays bounded |
| `etcd.manual-member-remove` | An operator removes a member by hand by mistake |
| `etcd.stop-at-once` | All control plane nodes are asked to reboot in the same second: one of them goes, the others refuse, and etcd keeps accepting writes |
| `etcd.leader-stops` | The node with the etcd leader reboots. Until the others have elected a new leader, etcd refuses everything the node still has to tell it, so the node tries again, and nothing it left behind stops the next node from rebooting |
| `etcd.address-selection` | With several networks, WireGuard included, etcd picks the right addresses |

### Upgrades and rollback

| ID | What it checks |
|---|---|
| `upgrade.minor-n1`, `upgrade.minor-n2` | An upgrade from the previous and from the second previous minor version, under load |
| `upgrade.patch` | A patch release under load |
| `upgrade.k8s-all-versions` | A Kubernetes upgrade through every supported version |
| `upgrade.interrupted` | Power is cut halfway through a node upgrade |
| `upgrade.bad-image` | A broken image: the node returns to the previous version by itself |
| `upgrade.rollback-manual` | A rollback started by the operator |
| `upgrade.staged` | An upgrade staged now and applied at the next reboot |
| `upgrade.large-cluster` | A staged upgrade of 50 nodes that respects PodDisruptionBudgets |
| `upgrade.extensions` | Extensions upgraded together with the system, and an extension of an incompatible version |
| `upgrade.from-talos` | A running Talos cluster moves to HeimdallOS node by node and back, using a corpus of real configurations |

### Reboot, shutdown and reset

| ID | What it checks |
|---|---|
| `lifecycle.reboot-clean` | A reboot under load: pods are evicted and data stays intact |
| `lifecycle.reboot-hung-mount` | With a hung NFS or RBD mount the node still reboots within the limit, and the log names the step that hung. `hack/heimdall/reboot-hung-nfs.sh` runs the NFS case on every release candidate in the release workflow and on demand in `heimdall-reboot-hung-nfs.yaml` |
| `lifecycle.reboot-k8s-api-down` | With the Kubernetes API down, the reboot does not hang |
| `lifecycle.reboot-force` | The forced mode, and progress shown to the operator |
| `lifecycle.shutdown-all` | The whole cluster is shut down and started again |
| `lifecycle.reset-confirm` | `reset` asks for confirmation and shows what it will erase; `--yes` works in scripts |
| `lifecycle.reset-targets` | Individual partitions are reset, and the system is reinstalled on the same disk |

### Configuration

| ID | What it checks |
|---|---|
| `config.apply-modes` | The `no-reboot`, `reboot`, `staged` and `try` modes, with rollback on a timer and on a failed health check |
| `config.patches` | Strategic merge and JSON patches, multi-document configurations, replaced lists and deleted keys |
| `config.all-kinds` | Every configuration document kind is applied, changed and removed, and the effect is checked through resources |
| `config.validation` | Invalid values produce an error with the path of the field and a hint |
| `config.cross-version` | A configuration from version N-1 and one from Talos of the same version are accepted unchanged |
| `config.secrets` | Secrets do not appear in logs or in command output |

### Disks and storage

| ID | What it checks |
|---|---|
| `storage.user-volumes` | User volumes on the system disk and on separate disks, with different file systems and quotas |
| `storage.raw-volumes` | Raw volumes, LUKS and LVM |
| `storage.encryption` | STATE and EPHEMERAL encrypted with a TPM key, a static key and a KMS; key rotation |
| `storage.disk-failure` | I/O errors, a disk that disappears, and its replacement |
| `storage.ephemeral-full` | A full EPHEMERAL volume: pods are evicted and the node stays up |
| `storage.csi-matrix` | Ceph, LINSTOR, Longhorn, NFS and local-path under load and during node failures |
| `storage.smart` | Disk health is visible through the API |

### Networking

| ID | What it checks |
|---|---|
| `network.static-dhcp` | Static addresses, DHCPv4 and DHCPv6, SLAAC and router advertisements |
| `network.bond` | LACP and active-backup bonds, a failed bond member, selectors by permanent address |
| `network.vlan-bridge` | VLANs, bridges, and VLANs on a bridge |
| `network.mtu` | MTU 1500, 9000 and 1430, and detection of a path that drops large packets |
| `network.routes-rules` | Routes, routing tables and rules |
| `network.bgp` | The built-in BGP support and a VIP announced through BGP |
| `network.dualstack-ipv6only` | Dual stack and IPv6 only |
| `network.firewall` | The node's nftables rules and the log of dropped packets |
| `network.cni-matrix` | Flannel, Cilium with and without kube-proxy, and Calico; NetworkPolicy, the Gateway API and MetalLB |
| `network.dns-ntp` | Our own DNS and NTP servers, their failure, and clock skew |
| `network.proxy` | An HTTP proxy for registries and for discovery |
| `network.diagnostics` | Ping, traceroute, packet capture and the connection list through the API |

### Containers and runtime

| ID | What it checks |
|---|---|
| `runtime.registry-mirrors` | Registry mirrors, authentication, the image cache, and a registry that is down |
| `runtime.image-verification` | Image signatures are verified and an unsigned image is refused |
| `runtime.runtimes` | gVisor and Kata as extensions, selected through RuntimeClass |
| `runtime.cgroups` | Memory and CPU limits are visible to applications (Java in a container), and out-of-memory kills of system services and pods |
| `runtime.static-pods-and-services` | Static pods and extension services, and their restarts |
| `runtime.container-limits` | Resource limits, PID limits and inotify limits under load |

### Extensions and drivers

| ID | What it checks |
|---|---|
| `extensions.install-matrix` | Every extension in the catalog is installed, its module loads, and it is removed |
| `extensions.live-install` | An extension is installed on a running node without rebuilding the image |
| `extensions.nvidia-no-gpu` | The NVIDIA driver on a node without a GPU does not send the node into a boot loop |
| `extensions.gpu-dra` | Kernel modules, CDI, a DRA driver and a job on a GPU (L4) |
| `extensions.custom-module` | A kernel module signed with our key loads, and an unsigned one does not |

### Security

| ID | What it checks |
|---|---|
| `security.api-authz` | Roles on the node API, revocation, access without permission, and enumeration of methods |
| `security.secureboot-tamper` | A replaced kernel or unified kernel image, and a change of the Secure Boot state |
| `security.pod-escape` | An attempt to get from a pod to the node and to raise privileges |
| `security.secrets-at-rest` | Machine configuration and etcd secrets are encrypted, and keys do not leak into logs |
| `security.discovery-poison` | Forged entries in the discovery service do not affect the cluster |
| `security.cis` | kube-bench for Kubernetes and for the operating system, with every exception explained |
| `security.kubescape` | The NSA and CISA guide, DISA STIG and MITRE ATT&CK through Kubescape |
| `security.fips` | A FIPS build in which all cryptography goes through the FIPS module |
| `security.cve-scan` | Images and dependencies are scanned, and findings above the threshold block the release |
| `security.supply-chain` | SBOM, VEX, signatures, attestations and a reproducible build |

The security stand from [design 0003](https://github.com/HeimdallOS/heimdall/pull/41) runs the attack scenarios continuously against the supported release lines.

### Observability and debugging

| ID | What it checks |
|---|---|
| `observability.logs-forwarding` | Service and kernel logs are forwarded, and nothing is lost across a reboot |
| `observability.metrics` | Metrics of the system, etcd, the kubelet and extensions |
| `observability.debug-broken-runtime` | A node with a broken containerd or kubelet is debugged without a shell |
| `observability.support-bundle` | The support bundle has what an engineer needs and no secrets |
| `observability.dashboard` | The console dashboard on different terminals |

### Command line and interfaces

| ID | What it checks |
|---|---|
| `ux.talosctl-all` | Every command's help, output, exit codes and errors, checked against a fixed list of rules |
| `ux.kubectl-node-api` | Node resources through the API Aggregation Layer, and RBAC on them |
| `ux.talosctl-compat` | `talosctl` from Talos works with HeimdallOS, and ours works with Talos |
| `ux.ecosystem` | talhelper, talm, Terraform and Cluster API |
| `ux.docs-newcomer` | An agent in the newcomer role installs, upgrades and recovers a cluster using only the documentation |
| `ux.docs-sre` | An agent in the on-call SRE role resolves three incidents: a node that does not boot, etcd without quorum, and pods that do not start |

### Long runs and scale

| ID | What it checks |
|---|---|
| `soak.7-days` | A week under the reference workloads with a random fault every hour; certificate rotation, memory leaks and log growth |
| `scale.100-nodes` | A cluster of 100 nodes: installation and upgrade times, load on the API and etcd |
| `scale.api-churn` | Mass creation and deletion of objects, and API latency |

### Standards and compliance

| ID | What it checks |
|---|---|
| `compliance.k8s-conformance` | The full Kubernetes conformance suite on every supported Kubernetes version |
| `compliance.ai-conformance` | The requirements of the CNCF Kubernetes AI Conformance program (L4, GPUs) |
| `compliance.dora-resilience` | A site failure and recovery with recovery time and data loss measured, reported against DORA articles 11, 12, 24 and 25 |
| `compliance.pci-dss` | Checks for PCI DSS requirements 1, 2, 6, 7, 8, 10 and 11, reported as requirement, feature and result |
| `compliance.cra` | SBOM, vulnerability handling, the support policy and disclosure, for the EU Cyber Resilience Act |
| `compliance.mapping-report` | The compliance mapping document built from the results of the latest run |

The compliance workflows are tracked in HeimdallOS/heimdall#38.

### Platforms on top

| ID | What it checks |
|---|---|
| `platform.cozystack` | Cozystack installed with a tenant, databases, virtual machines and nested Kubernetes clusters, and the system upgraded underneath |
| `platform.kubevirt-migration` | Virtual machines live-migrate while nodes are upgraded |
| `platform.stretch-cluster` | A cluster stretched over two sites with a witness, and the loss of a site |

### Hardware and architectures

| ID | What it checks |
|---|---|
| `hardware.arm64` | All basic scenarios on ARM |
| `hardware.rpi5` | Raspberry Pi 5: installation, upgrade, and reboots that do not hang |
| `hardware.nic-matrix` | Different network cards and drivers (L4) |
| `hardware.bmc-redfish` | Power on, power off and network boot through Redfish or IPMI |

## Which scenarios come first

1. The ones that fail most often in practice and cost the most when they do: `install.iso-single-disk`, `upgrade.minor-n1`, `upgrade.bad-image`, `etcd.quorum-loss`, `lifecycle.reboot-hung-mount`, `config.apply-modes`, `network.bond` and `storage.disk-failure`.
2. The rest of L1, then L2 (data center networks and air-gapped installation), then long runs and scale, then L4.
3. The agent runner joins with the first group: it runs the same scenarios and the `ux.docs-*` walk-throughs.
