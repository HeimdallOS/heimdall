<!-- SPDX-License-Identifier: Apache-2.0 -->

# Releases, versions and support

This page describes how HeimdallOS is versioned, which releases receive fixes and for how long, and what has to pass before a release is published.
The build itself is done by [`.github/workflows/heimdall-release.yaml`](../../.github/workflows/heimdall-release.yaml): it builds the images, boots them in QEMU, runs the integration tests, and only then publishes the images to `ghcr.io/heimdallos`, signs them and creates the GitHub release.

## Version numbers

While HeimdallOS keeps the Talos API and machine configuration format, its major and minor version are those of the Talos release it is compatible with.
HeimdallOS 1.15 accepts configurations written for Talos 1.15 and is managed with `talosctl` 1.15, so a user can see at a glance which way a migration works in both directions.
A release tag adds a HeimdallOS counter after the Talos version: the first release is `v1.15.0-heimdall.1`, and the next build of the same base with our own fixes is `v1.15.0-heimdall.2`.

When the APIs of the two projects diverge, HeimdallOS will move to its own numbering, starting with major version 2, and publish a table of which HeimdallOS version is compatible with which Talos version.

## Channels

**Edge** is a build of the newest commit on main whose checks and QEMU tests passed.
It is published every Monday as a prerelease named `v1.15.0-edge.<YYYYMMDD>`, so that testers always have something recent to try.
Edge builds are for testing only and receive no fixes; the next edge build replaces the previous one.
The workflow that picks the commit is described in [the development process](ai-assisted-development.md#weekly-edge-releases).

**Stable** releases follow the minor releases of Talos, which come out about every four months, shortly after a new minor version of Kubernetes.
Patch releases come out as fixes land, usually every one or two weeks.

## What is supported

> This section is a proposal for the community meeting on 15 December 2026.
> It becomes the policy once the maintainers accept it there.

We support the two newest minor versions.
The current one receives bug fixes and small improvements, and the previous one receives fixes for security problems and critical bugs only.
When a new minor version comes out, the oldest supported one reaches its end of life and the release notes say so.

An upgrade to a new minor version is supported from each of the two previous minor versions, and CI tests both paths before the release.
A user who is further behind upgrades in steps.

Each HeimdallOS release supports the same six minor versions of Kubernetes as the Talos release it is based on.
CI tests the newest and the oldest of them and the default version.

This support window is also the period during which we publish security updates, which the EU Cyber Resilience Act asks a manufacturer to state.

### Long-term support

Companies that certify a platform once and run it for years cannot follow a new minor version every four months.
For them, one minor version a year becomes a long-term support line, which receives security fixes and fixes for critical bugs for 24 months after its first release.
HeimdallOS 1.15 is the first long-term support line.

An upgrade from one long-term support line to the next is tested in CI before the newer line is released, so that a user can move from line to line without stopping at every minor version in between.
Long-term support lines follow the Kubernetes versions of their Talos base; when those reach their end of life upstream, the line moves to a newer Kubernetes version in a patch release, and the release notes say so in advance.

### Dates published in advance

The releases page lists, for every supported version, the date of its first release and the date on which its support ends.
An end-of-support date is published at least a year before it comes, and every release note repeats it, so that nobody learns about it from a failed security scan.

### Deadlines for security fixes

When a vulnerability affects a supported version, we publish a fixed release within a deadline that depends on its severity under CVSS:

| Severity | Fixed release within |
|---|---|
| Critical | 7 days |
| High | 30 days |
| Medium and low | the next regular patch release |

The deadline starts when the vulnerability becomes known to the maintainers, through a report under [SECURITY.md](../../SECURITY.md) or a public advisory.
Every long-term support line gets the fix within the same deadline as the current version.

### SBOM and VEX

Every release ships an SBOM of its images, signed with cosign, and a VEX document next to it.
The VEX document states, for each known CVE in a component of the image, whether it affects HeimdallOS, and why not when it does not: for example, because the vulnerable code is not built or cannot be reached.
A scanner that reads VEX then reports only the vulnerabilities that matter, instead of every CVE in every package.

## Fixes from Talos

Most of the code still comes from Talos, so most fixes do too.
We are adding a bot that looks at new commits and patch releases in Talos once a week, picks the fixes for bugs and security problems, and opens a pull request for each with a link to the original commit.
Until it runs, the maintainers port these fixes by hand.
Files inherited from Talos keep their MPL-2.0 notice when a fix is applied to them.
A maintainer reviews the pull request like any other, and the change goes through the same tests.

## What a release must pass

Deterministic tests are the basis of every release decision, because they are cheap and give the same answer every time.
They include the unit tests, the integration tests in a QEMU cluster, Kubernetes conformance, and the scenarios from the [scenario catalog](../testing/scenario-catalog.md) that the [test strategy](../testing/strategy.md) schedules for each kind of build.

AI agents add what a script cannot check: whether a user can follow the documentation to the end, whether error messages make sense, how the system behaves when something unexpected happens, and why a failure happened.
Each agent receives a scenario and a fresh QEMU cluster on our runners, carries the scenario out as a user would, and posts a verdict with a terminal recording, the logs and the step where it got stuck.
The agents work in roles: a newcomer who uses only the documentation, an on-call SRE who handles failures and recovery, a UX reviewer who reads every message and exit code, and a red team member who tries to get around the checks and break a node through the API.

These scenarios make up the agent pass for a release.
We chose them from the problems that users of Talos report most often:

| # | Scenario |
|---|---|
| 1 | Install from scratch following the documentation: from the ISO to a three-node cluster and a kubeconfig |
| 2 | Upgrade from each of the two previous minor versions, upgrade Kubernetes, and roll back |
| 3 | A failed upgrade with a broken image, after which the node returns to the previous version by itself |
| 4 | A reboot with a hung NFS or RBD mount, and a reboot while the Kubernetes API is down |
| 5 | `reset` and `reboot`: the confirmation and an output that says what will happen |
| 6 | etcd restored from a backup after the loss of two of three control plane nodes |
| 7 | A wrong network configuration applied in `try` mode and rolled back |
| 8 | Disk layouts: a single disk, user volumes, RAID |
| 9 | The NVIDIA extension on a node without a GPU, which must not send the node into a boot loop |
| 10 | Discovery and KubeSpan through our discovery service |
| 11 | Installation in an isolated network with a local registry |
| 12 | Configuration patches: multi-document configurations and replaced lists |
| 13 | Finding the cause of a crashing pod and of a network problem without a shell, with the tools the system provides |

Every release candidate runs all thirteen, and every weekly edge build runs a shorter set: scenarios 1, 2, 4 and 10.

The agents post their verdicts as QA comments that start with `### QA Result: PASS`, `FAIL` or `BLOCKED`, in the format described in [the development process](ai-assisted-development.md#qa-verdicts).
A release is published only when no scenario has a `FAIL` verdict.
