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

## 2. The first HeimdallOS release

The first release is built from Talos v1.14 and stays compatible with it: the same API, the same machine configuration format, and the same upgrade path.
We publish installer and system images to `ghcr.io/heimdallos` and run our own instance of the Image Factory, the service that builds images with the system extensions and kernel arguments that a user selects.
The Image Factory is open source under MPL-2.0, so we can run it as it is and change it later.

## 3. An open discovery service

Talos nodes find each other through a discovery service, and by default they use the instance that Sidero Labs hosts, whose code is not under an open source license.
We are writing a new discovery service under Apache-2.0 that speaks the same protocol, and HeimdallOS will use it by default.
Anyone will be able to run their own instance.

## 4. A kubectl plugin as an alternative to talosctl

`talosctl` keeps working, and we add a second way to manage nodes from the tools that Kubernetes users already know.
First comes a `kubectl` plugin that talks to the same node API as `talosctl`.
Then comes an API server registered through the Kubernetes API Aggregation Layer, which exposes node resources, such as network links, disks and the machine configuration, as Kubernetes resources.
With it, `kubectl get` and `kubectl describe` work for nodes, and access to them is granted with Kubernetes RBAC instead of separate client certificates.

## 5. Safer changes and backups

We bring over ideas from the kuberoot project that do not break compatibility with Talos:

- A configuration change that cuts a node off from the cluster is rolled back automatically after a timeout.
- The control plane is backed up to S3-compatible storage on a schedule, and a cluster can be restored from that backup.
- System extensions are installed and upgraded as packages, with versions and dependencies.

## 6. Optional SSH access

HeimdallOS keeps the API-only model by default, and the base image does not include SSH.
For users who need a shell on a node, for example during a migration or on hardware that is hard to debug through the API, we plan an SSH system extension.
It is installed only when a user adds it to the image, runs as an extension service with its own minimal shell and tools, takes its keys from the machine configuration, and records every session in the node log.
Nodes without the extension stay exactly as they are.

## 7. A clean-room implementation under Apache-2.0 (about one year)

This is the largest item on the roadmap.
Its goal is to move HeimdallOS from MPL-2.0 to Apache-2.0, so that the companies that build products on it have no file-level obligations and the project fits the licensing policy of the Cloud Native Computing Foundation.

The work has two parts, and [LICENSING.md](LICENSING.md) describes the rules for both:

1. We ask the authors of the inherited code to relicense it. Sidero Labs, now part of Yardi, holds the copyright in most of it, so its answer decides how much has to be rewritten.
2. We reimplement the rest in a clean room. For each component, one group reads the MPL-2.0 code and writes a specification and black-box tests, and another group, which has not read the code, writes a new implementation under Apache-2.0. The new implementation must pass the same tests and keep the same API, so that users notice nothing.

We start with the components where we diverge from Talos anyway: the discovery service, the build tooling and the new features from items 3 to 6.
Then come the node services, the network and storage controllers, and finally the core of `machined`.
By the end of this work, every file in the repository should be under Apache-2.0, and MPL-2.0 should remain only in unmodified third-party dependencies.

## 8. Application to the CNCF Sandbox

When the project has its own releases, maintainers from more than one organization, and most of its code under Apache-2.0, we will apply for the CNCF Sandbox.
The foundation has accepted MPL-2.0 projects before, for example OpenTofu in 2025, so the application does not have to wait for the last file to be relicensed.
