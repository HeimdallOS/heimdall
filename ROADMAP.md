# Roadmap

This roadmap lists the work that the maintainers have agreed on so far, in the order we plan to do it.
The community meeting reviews it every month, and anyone can propose a change in an issue or at the meeting.
Each item links to a tracking issue once work on it starts.

## 1. Our own CI and a test pipeline for every release

Talos runs its CI on machines that belong to Sidero Labs, so none of the inherited workflows can run in this repository.
We are setting up our own runners with hardware virtualization, so that the pipeline can boot real HeimdallOS clusters in QEMU.

Every pull request and every release goes through the same pipeline: the build, unit tests, integration tests on a QEMU cluster, Kubernetes conformance, an upgrade and a rollback between versions, and checks of the command-line experience.
The last group runs the `talosctl` and `kubectl` commands that users run most often and checks that their help text, output and error messages tell a user what happened and what to do next.
A release is published only when the whole pipeline passes.

The pipeline grows into a full test of the distribution under conditions close to production:

- Coverage is measured against an inventory generated from the code: every machine configuration field, API method, `talosctl` command and resource type must be exercised by at least one scenario.
- Clusters run on virtual hardware that looks like real servers (UEFI, Secure Boot with a TPM, several disks and network cards, bonds, VLANs, IPv6, network boot), in networks that look like a data center (BGP, proxies, air-gapped registries), at a scale of up to 100 nodes, and later on physical servers, Raspberry Pi 5 and ARM machines.
- Failures are injected into every scenario: power loss, network partitions, packet loss, slow and full disks, clock skew, out-of-memory conditions and crashed system services. Invariants are checked throughout: no data is lost, etcd does not split, and no node ends up in a reboot loop.
- Real workloads run during every long test: databases with continuous integrity checks, Ceph, LINSTOR, Cilium, KubeVirt with live migration, and Cozystack.
- Every release candidate runs for seven days under load with random failures.
- AI agents run the same scenarios as operators would and follow the documentation as new users would, and report where they got stuck.

Each release also publishes compliance results: Kubernetes conformance, CNCF Kubernetes AI Conformance once we have GPU hardware, the CIS benchmarks, the NSA/CISA hardening guide and DISA STIG checks, an SBOM and signatures for every artifact, and FIPS 140-3 builds that are free for everyone.
For regulations that apply to operators rather than to an operating system, such as the EU Cyber Resilience Act, DORA, PCI DSS 4.0 and NIS2, we publish a mapping from each requirement to the HeimdallOS feature and the test that covers it, with evidence from the latest run.

## 2. The first HeimdallOS release

The first release is built from Talos v1.14 and stays compatible with it: the same API, the same machine configuration format, and the same upgrade path.
We publish installer and system images to `ghcr.io/heimdallos` and run our own instance of the Image Factory, the service that builds images with the system extensions and kernel arguments that a user selects.
The Image Factory is open source under MPL-2.0, so we can run it as it is and change it later.

## 3. An open discovery service

Talos nodes find each other through a discovery service, and by default they use the instance that Sidero Labs hosts, whose code is not under an open source license.
We wrote a new discovery service under Apache-2.0 that speaks the same protocol: [HeimdallOS/discovery-service](https://github.com/HeimdallOS/discovery-service). HeimdallOS will use it by default once it has been tested with real nodes.
Anyone will be able to run their own instance.

## 4. kubectl instead of talosctl

Every task that a user does with `talosctl` today becomes possible with `kubectl`, so that nobody needs a second CLI with its own configuration and certificates.
Each node serves a Kubernetes-style API, `node.heimdallos.dev`, which works before a cluster exists and is registered through the Kubernetes API Aggregation Layer once it does.
Node state, such as network links, disks and services, becomes Kubernetes resources, and operations such as upgrades, reboots and resets become resources that Kubernetes RBAC grants and the Kubernetes audit log records.
A reset or a disk wipe is refused unless it names the node it is sent to, and the server refuses a reset that would leave etcd without quorum.
`talosctl` becomes a thin alias that forwards the old commands to the node API and shows the matching `kubectl` command; the `talosctl` published by Sidero Labs also keeps working because the API stays compatible. The design is in [docs/design/0001-kubectl-node-api.md](docs/design/0001-kubectl-node-api.md).

## 5. Safer changes and backups

We bring over ideas from the kuberoot project that do not break compatibility with Talos:

- A configuration change that cuts a node off from the cluster is rolled back automatically after a timeout.
- The control plane is backed up to S3-compatible storage on a schedule, and a cluster can be restored from that backup.
- System extensions are installed and upgraded as packages, with versions and dependencies.

## 6. Installation without manual steps

Adding servers should not take more than racking and cabling them.
A provisioning service that runs in the cluster boots new servers over the network, reads their hardware, and shows each of them as a `Machine` resource.
Roles are assigned by rules, such as "servers with GPUs become GPU workers", and servers are powered on and switched to network boot through Redfish or IPMI.

The TPM is part of this from the start.
A server is identified by the endorsement key of its TPM, and the operator can load the list of keys from the purchase order.
Before it receives a configuration, the server proves with a TPM quote that it booted our signed image with Secure Boot on.
The cluster secrets in its machine configuration are encrypted so that only that TPM can decrypt them, and its disks are encrypted with a key bound to the TPM.
A server without a TPM can join only after an operator approves it by hand.

For smaller clusters, a single `heimdall init` command finds nodes that wait in maintenance mode, shows their hardware and disks, generates the configuration, bootstraps the cluster and saves the kubeconfig.

## 7. Optional SSH access

HeimdallOS keeps the API-only model by default, and the base image does not include SSH.
For users who need a shell on a node, for example during a migration or on hardware that is hard to debug through the API, we plan an SSH system extension.
It is installed only when a user adds it to the image, runs as an extension service with its own minimal shell and tools, takes its keys from the machine configuration, and records every session in the node log.
Nodes without the extension stay exactly as they are.

## 8. A clean-room implementation under Apache-2.0 (about one year)

This is the largest item on the roadmap.
Its goal is to move HeimdallOS from MPL-2.0 to Apache-2.0, so that the companies that build products on it have no file-level obligations and the project fits the licensing policy of the Cloud Native Computing Foundation.

The work has two parts, and [LICENSING.md](LICENSING.md) describes the rules for both:

1. We ask the authors of the inherited code to relicense it. Sidero Labs, now part of Yardi, holds the copyright in most of it, so its answer decides how much has to be rewritten.
2. We reimplement the rest in a clean room. For each component, one group reads the MPL-2.0 code and writes a specification and black-box tests, and another group, which has not read the code, writes a new implementation under Apache-2.0. The new implementation must pass the same tests and keep the same API, so that users notice nothing.

We start with the components where we diverge from Talos anyway: the discovery service, the build tooling and the new features from items 3 to 6.
Then come the node services, the network and storage controllers, and finally the core of `machined`.
By the end of this work, every file in the repository should be under Apache-2.0, and MPL-2.0 should remain only in unmodified third-party dependencies.

## 9. Virtual machines as an optional extension

Talos 1.15 added a hypervisor that runs virtual machines on the node through libvirt and QEMU and is configured with the `VirtualMachineConfig`, `VirtualMachineProfileConfig`, `ContentLibraryConfig` and `StoragePoolConfig` documents.
HeimdallOS does not include it: the feature was less than a month old when we forked and its tests were not stable.
QEMU and libvirt themselves ship as separate system extensions, but the code that manages them lives in the base system: its controllers, API services and configuration documents run in machined on every node, and the boot, shutdown, reboot and upgrade sequences wait at a virtual machine shutdown step, including on nodes that never run a virtual machine.
Our first release is compatible with Talos v1.14, which never had this feature, so removing it breaks no supported configuration.

A machine configuration that contains one of these documents is rejected with an error that names the document, so that a node never starts without virtual machines its operator declared.
We plan to bring virtualization back later as an optional system extension, installed only on the nodes that need it.
The `CPUPartitionConfig` and `WorkloadResourceConfig` documents keep their `virtualMachines` sections, so that such an extension can run its guests in a cgroup that Talos already bounds.

## 10. Application to the CNCF Sandbox

When the project has its own releases, maintainers from more than one organization, and most of its code under Apache-2.0, we will apply for the CNCF Sandbox.
The foundation has accepted MPL-2.0 projects before, for example OpenTofu in 2025, so the application does not have to wait for the last file to be relicensed.
