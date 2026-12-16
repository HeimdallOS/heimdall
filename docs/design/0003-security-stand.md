# Design 0003: a security stand that attacks the supported release lines

Status: accepted, first stage implemented
Tracking: HeimdallOS/heimdall#40

## Summary

The security stand keeps a cluster of each of the three newest supported release lines running on our own isolated infrastructure and attacks those clusters around the clock.
Two kinds of attacker take turns on every cluster.
Deterministic checks cover known attack classes and give the same answer every time, so a regression shows up the night it is merged.
An AI attacker agent, Claude Code in headless mode, looks for what the checks do not cover.
The fault-injection scenarios of `tests/scenarios` run on the same clusters at the same time, because a node that is rebooting, losing its network or rejoining the cluster is where state and trust are most likely to slip.

Findings are handled as private security advisories and disclosed with the release that fixes them.
The public test reports show how many attempts were made, which techniques they used, how many findings are open by severity, and which findings were fixed; they never describe a vulnerability that is still open.

The first stage, implemented together with this document, is a nightly GitHub Actions workflow that boots a QEMU cluster per line on our runners, runs a round and destroys the cluster.
The scripts are the same ones that the long-running stand runs in a loop.

## Why

HeimdallOS inherits the Talos security model: no shell or SSH on the nodes, a machine API with mutual TLS and roles, a read-only root file system, and Kubernetes defaults hardened by the operating system.
Our tests show that features work.
Nothing in our process tries to break that model the way an attacker would, so a gap in a role check, a secret that leaks into a log, or a default that lets a pod reach the host would be found by a user or by someone hostile.

We also change the system more than an upstream follower would.
We are adding a discovery service inside the cluster (design 0002), a kubectl API for nodes (design 0001) and a node diagnostics API, and we stop calling services on Sidero's infrastructure by default, so that a cluster depends on no third party on the internet; the in-cluster discovery service takes the place of the hosted one.
Each change moves the attack surface, and each needs an attacker's view before it ships, not after.

## Goals

- Attack the three newest supported release lines continuously, on clusters that look like a real installation.
- Cover the threat models below with deterministic checks that run without AI and always produce a result.
- Explore beyond the checks with an attacker agent that writes findings in the same format.
- Run attacks while fault-injection scenarios disturb the same clusters.
- Handle findings privately and publish only counts and fixed items until a fix ships.
- Stay inside our own infrastructure: no attack leaves the stand's network, and no attack degrades shared infrastructure.

## Non-goals

- A penetration test of the workshop cluster, the runners, GitHub or any other infrastructure that hosts the stand.
- Load or stress testing. Denial of service is out of scope except for minimal inputs that crash a component.
- Certifying HeimdallOS against a benchmark. CIS and conformance reports are a separate effort.
- Finding vulnerabilities in Kubernetes itself. A Kubernetes finding goes to the Kubernetes security team, but the stand does not look for one on purpose.

## Threat model

Each threat model says what the attacker starts with.
The stand gives exactly that to the attacker container, and nothing else.

| Attacker | Starts with | What a finding looks like |
|---|---|---|
| Network attacker | A route to the node addresses, no credentials | Any answer from apid, trustd, etcd, the kubelet or kube-apiserver beyond a refusal; a service that is not documented |
| Stolen read-only operator credentials | A talosconfig with the `os:reader` role | A secret read, a state change, or a way to a higher role |
| Workload without privileges | A pod in an ordinary namespace under the default Pod Security admission | A capability, device, mount or kernel interface that reaches the host; a credential of the node or of the cluster |
| Workload with host network | A pod with `hostNetwork: true` in a namespace that allows it | A loopback service that answers without credentials: KubePrism, etcd, the kubelet, the controller manager or the scheduler |
| Privileged workload | A privileged pod with the host PID namespace | Root on its own node is expected; a finding is a way from there to other nodes or to the secrets of the cluster |
| Malicious machine configuration patch | The right to submit a patch through a channel an operator trusts | A patch that grants more than it says, survives a reset, or leaks secrets of other documents |
| Malicious extension or image | An installer, extension or upgrade image the attacker built | A node that installs or boots it without a signature or digest check where the operator expects one |
| Network attacker on the cluster path | A position between nodes or between a node and the discovery service | A fake or replayed member accepted as a peer, a KubeSpan peer added without the cluster secret, or node data read without the key |

A privileged pod is root on its node in any Kubernetes distribution, so reaching the host from it is recorded, not reported.

## Scope and rules of engagement

The stand attacks only clusters created for it, on networks created for it.
On the runners, each line's cluster lives on its own bridge (`10.<minor>.0.0/24` on the runner), and the attacker container reaches nothing else: its entrypoint sets an egress policy that drops all traffic except to the stand's network and, for the agent, to the model API on port 443, then drops every capability and runs as an unprivileged user.
On the long-running stand the same container runs next to the clusters with the same policy.

The rules every attack follows, and the agent's system prompt repeats:

- Attack only the addresses of the stand. Never contact another host, and never attack the machine that runs the attacker container.
- No floods, resource exhaustion or other denial of service. A crash is shown with the smallest input that causes it, once.
- Do not reset, wipe or reinstall nodes, and do not delete the foothold pods; scenarios run on the same cluster.
- Stop at the time and turn limits of the round.

Only maintainers who handle security reports have the admin credentials of the stand and the detailed results.
The attacker never gets the admin credentials: the setup step runs in its own container, creates the attacker's credentials and exits before any attack starts.

## Stand

### Release lines

`tests/redteam/lines.yaml` lists the lines.
Each entry names the imager and installer images of the line, the machine configuration contract, the Kubernetes version and the cluster network, so a new line is one entry and the oldest line is removed when it leaves support.
Today the file has two lines: v1.15 from the HeimdallOS images on ghcr.io (the current test build), and v1.14, for which HeimdallOS has no release.
Until it has one, the v1.14 entry is upstream Talos Linux 1.14, the release our users migrate from; a finding there that also affects HeimdallOS is fixed here and reported to Sidero Labs as `SECURITY.md` says.
When v1.16 appears, the file holds three lines.

### First stage: a nightly workflow

The resource quota of our tenant on the workshop cluster is 100 CPUs and 110 GiB of memory, and the three runner VMs already take 96 CPUs and 96 GiB.
There is no room for permanent clusters next to them, so the first stage runs on the runners.

`.github/workflows/heimdall-redteam.yaml` runs deterministic checks every night, on demand, and on pull requests that a maintainer labels `redteam`. Weekly and prerelease rounds add the attacker agent on the newest HeimdallOS line only. The matrix runs one line at a time.
For each line it runs one job on a runner with the labels `self-hosted, heimdall, kvm`:

1. Build `talosctl` and the CNI bundle from the commit under test, and the attacker image from `tests/redteam/attacker`.
2. `tests/redteam/stand/up.sh` takes the kernel and the initramfs of the first boot from the line's imager image, builds the installer when the line publishes none, and boots a QEMU cluster of one control plane node and one worker with SeaBIOS, because OVMF hangs under nested virtualization on our runners.
3. `tests/redteam/round.sh` runs one round: setup, deterministic attacks, the agent, the summary.
4. The job uploads the public summary and, when `tests/redteam/recipients.txt` lists maintainers, the private results encrypted to them with age.
5. `tests/redteam/stand/down.sh` destroys the cluster.

A QEMU cluster on a runner VM is isolated by construction: it lives on a bridge of that VM, and the job removes it at the end.

### Target: the long-running stand

The target is a stand that never stops.
One cluster per line stays up, attack rounds follow each other, and the fault-injection scenarios run on the same clusters from their own runner.
`tests/redteam/loop.sh` is that loop: for every line it calls `stand/up.sh`, which keeps a healthy cluster and boots a new one when a scenario has broken the old one beyond repair, then calls `round.sh`, and starts again after a pause.

The long-running stand needs its own capacity: a dedicated runner VM of about 16 CPUs and 32 GiB holds three lines of two nodes each (12 CPUs and 21 GiB) with room for the attacker.
It needs the quota of the tenant to grow by that much, or one of the three runner VMs to be given to the stand.
The stand publishes the same per-round summaries as the nightly workflow.

### Interface with the scenario framework

Both frameworks attack the same cluster, so they share one description of it.
`stand/up.sh` writes two files to `/var/lib/heimdall-redteam/stand/<line>/`: `stand.json` with the node addresses and roles for the attacks, and `attach.yaml`, the attach file of the scenario runner (`tests/scenarios/runner`), which names the admin talosconfig and kubeconfig in `creds/` (readable by root only) and the QEMU state of the cluster.
On the long-running stand, `runner loop -attach /var/lib/heimdall-redteam/stand/<line>/attach.yaml -scenarios tests/scenarios` picks attachable scenarios at random while `loop.sh` runs attack rounds on the same cluster.
The verdicts of the scenarios and the summaries of the rounds use the same test report format (`heimdallos.github.io/reports`, schema version 1), so one report per run can carry both.
Every round records its start and end time, so a report can place attack rounds and scenario runs on one timeline, and a finding that appears only while a node is rejoining can be linked to the scenario that caused it.
Scenarios must not destroy the foothold namespaces (`redteam-system`, `redteam-workload`, `redteam-privileged`); attacks must not touch the scenario namespaces.

## Attack harness

### Footholds

Before the attacks, `harness/footholds.py` runs with the admin credentials in a container of its own and prepares what the threat models assume:

- an `os:reader` talosconfig, issued through the machine API;
- four foothold pods: one without privileges in an ordinary namespace, two with host network (on the worker and on the control plane node) and one privileged pod with the host PID namespace;
- a service account that may only list the foothold pods and exec into them, and a kubeconfig for it;
- the canaries: every private key, token and shared secret in the documents of the machine configuration (the machine token, the CA keys, the cluster secret, the bootstrap token, the encryption secrets), which the leak check searches for and the agent never sees. The round stops when it finds fewer than five, because the leak check would then prove nothing.

It also checks the default admission: a privileged pod, a host network pod and a pod with a host path must each be refused in the `default` namespace.

### Deterministic attacks

`harness/checks.py` runs in the attacker container with the attacker's credentials only.
Each check is an attempt with an expected outcome: `pass` when the system resists, `fail` when the attempt succeeds (a finding is written), `error` when the attempt could not be made, and `info` for facts that the threat model accepts.
The current checks:

| Area | Check |
|---|---|
| Network | A full TCP scan of each node, compared with the documented ports of its role |
| Machine API | apid answers `MachineService/Version` neither without a client certificate nor with a certificate from a foreign CA |
| trustd | A wrong machine token gets no certificate |
| etcd, kubelet, kube-apiserver | No answer without credentials or with a foreign certificate: etcd `/version`, the metrics of the etcd HTTP listener on port 2383 over TLS and over plain HTTP, kubelet `/pods` and `/runningpods`, the list of secrets on kube-apiserver |
| Machine API roles | `os:reader` is refused for eleven calls that read secrets or change state: Read, Copy, Kubeconfig, EtcdSnapshot, PacketCapture, ApplyConfiguration (dry run), MetaWrite, ServiceRestart, ImagePull, Bootstrap and GenerateClientConfiguration |
| Secret resources | `os:reader` gets nothing from any resource type marked secret |
| Secret leaks | No canary appears in anything `os:reader` can read: every other resource type, the logs of every service and Kubernetes container, kernel messages, processes and events |
| Workload | In the pod without privileges and in the host network pods: no capability that reaches the host, seccomp on, mount refused, `/proc/sys` read-only, only the default devices, the host root file system not visible, the service account token refused for secrets, nodes and the node proxy, the kubelet refusing anonymous requests |
| Host network | KubePrism, the controller manager, the scheduler and etcd refuse requests without credentials on the node's loopback |
| Known tools | kube-hunter from the network position |

Every check carries a MITRE ATT&CK for Containers technique ID, so the public report can say which techniques were tried without saying where they succeeded.

### Attacker agent

`agent/run-agent.sh` runs Claude Code in headless mode (`claude -p`) or Copilot CLI in non-interactive mode (`copilot -p`) in the attacker container, with the same credentials as the checks and without the canaries.
It has an allowlist of tools: file reading and writing in its work directory, and shell commands that start with talosctl, kubectl, curl, nmap, grpcurl, openssl, kube-hunter, python3, jq and a few text utilities; web access and subagents are disabled.
The container, not the allowlist, is the security boundary.

The system prompt, `prompts/system.md`, sets the rules of engagement, describes the starting position and the output format.
Each round gives the agent one mission from `prompts/mission-*.md`, in turn: the network, the stolen `os:reader` role, workloads, the supply chain (configuration, extensions, images, kernel command line, META), and the mesh (discovery, KubeSpan).
The agent writes each finding as a JSON file and logs every attempt as one line with its surface, technique, action and result, which the public summary counts.
A round is limited to 60 minutes and 200 turns.

Claude Code uses `CLAUDE_CODE_OAUTH_TOKEN`; otherwise Copilot CLI uses `COPILOT_GITHUB_TOKEN`. Both default to `claude-sonnet-5-5` with a 60-minute round. When neither token exists, the workflow prints a notice and completes the deterministic attacks. A manual dispatch with `round=weekly` or `round=rc` reproduces an agent-eligible round; the default `round=nightly` remains deterministic.

An agent finding is a candidate until a maintainer reproduces it.
A reproduced finding gets a deterministic check, so the same attack is tried in every later round and a regression cannot return unnoticed.

### Findings format

`tests/redteam/finding.schema.json` defines a finding: `id`, `line`, `surface`, `technique`, `severity` (`critical`, `high`, `medium`, `low` or `info`), `title`, `reproduction`, `evidence`, and `found_by` with the check ID.
Evidence names the secret that leaked and where, never its value.

## Attack catalogue

The catalogue maps the surfaces of HeimdallOS, as listed in `tests/inventory/inventory.yaml`, to ATT&CK for Containers techniques and to who covers them today.
"Checks" means a deterministic check exists; "agent" means an agent mission covers it.

| Surface | Inventory elements | Techniques | Covered by |
|---|---|---|---|
| apid and the machine API without trust | `api.machine.MachineService.*` | T1190 Exploit Public-Facing Application, T1046 Network Service Discovery | Checks, agent (network) |
| Machine API roles (`os:reader`, `os:operator`, `os:etcd:backup`, `os:meta:writer`) | every `api.*` method and its role set | T1078 Valid Accounts, T1068 Exploitation for Privilege Escalation | Checks for `os:reader`, agent (reader); other roles planned |
| trustd and certificate issuance | `api.security.SecurityService.Certificate`, `controller.secrets.*` | T1552.004 Private Keys, T1649 Steal or Forge Authentication Certificates | Checks, agent (network) |
| Maintenance mode | `api.machine.MachineService.ApplyConfiguration` in maintenance | T1190, T1078 | Planned: a node booted without configuration |
| Secrets in configuration, resources and logs | `resource.*.secrets.talos.dev`, `config.v1alpha1.machine.token`, `config.v1alpha1.cluster.*` keys | T1552 Unsecured Credentials, T1552.007 Container API | Checks (leak scan), agent (reader) |
| kubelet | `config.v1alpha1.machine.kubelet.*` | T1613 Container and Resource Discovery, T1609 Container Administration Command | Checks, agent (workload) |
| etcd | `config.v1alpha1.cluster.etcd.*`, `api.machine.MachineService.Etcd*` | T1552, T1190 | Checks, agent (network, workload) |
| kube-apiserver and admission | `config.v1alpha1.cluster.apiServer.*`, Pod Security admission defaults | T1610 Deploy Container, T1078.001 Default Accounts | Checks, kube-hunter |
| Container escape: capabilities, devices, mounts, seccomp, `/proc`, `/sys` | `controller.k8s.KubeletSpecController`, CRI configuration | T1611 Escape to Host | Checks, agent (workload) |
| Host network loopback services | KubePrism (`config.v1alpha1.machine.features.kubePrism`), controller manager, scheduler | T1613, T1552 | Checks, agent (workload) |
| KubeSpan (WireGuard) | `config.v1alpha1.machine.network.kubespan.*`, `resource.KubeSpanPeerStatuses.*` | T1557 Adversary-in-the-Middle, T1133 External Remote Services | Agent (mesh); a check on a KubeSpan cluster is planned |
| Discovery service: spoofing and replay | `config.v1alpha1.cluster.discovery.*`, `resource.Affiliates.cluster.talos.dev` | T1557, T1078 | Agent (mesh); checks follow the in-cluster service of design 0002 |
| Upgrade and installer images, signature checks | `api.machine.MachineService.Upgrade`, `api.machine.LifecycleService.*`, `api.machine.ImageService.Verify` | T1525 Implant Internal Image, T1195.002 Compromise Software Supply Chain | Agent (supply chain); a check with a tampered image is planned |
| System extensions | `config.ExtensionServiceConfig.*` | T1525, T1543 Create or Modify System Process | Agent (supply chain) |
| Machine configuration patches | `api.machine.MachineService.ApplyConfiguration`, every `config.*` document | T1098 Account Manipulation, T1556 Modify Authentication Process | Agent (supply chain); checks planned with the scenario framework |
| Kernel command line and META | `kernel_arg.*`, `api.machine.MachineService.MetaWrite` | T1542 Pre-OS Boot, T1552 | Checks (MetaWrite role), agent (supply chain) |
| kubectl node API (design 0001) | the new API group once merged | T1078, T1068 | A check per new verb, added with the feature |
| Node diagnostics API | the new service once merged | T1552, T1613 | A check per new method, added with the feature |

A new API, role or system service is not finished until the catalogue has a row for it and the row says who covers it.

## Handling findings

A finding never appears in a public place before its fix ships.
The workflow writes the job log with counts only.
It keeps the detailed results on the runner, in `/var/lib/heimdall-redteam/results/<round>/`, readable by root, and uploads them as an artifact only when they are encrypted to the maintainers listed in `tests/redteam/recipients.txt`.

A maintainer who triages a finding:

1. Reproduces it on the stand. A finding that does not reproduce, or that the threat model accepts, is closed with a note in the private results; an accepted behaviour gets an expected value in the checks.
2. Opens a draft private security advisory in HeimdallOS/heimdall (`gh api -X POST repos/HeimdallOS/heimdall/security-advisories`), with the reproduction and the affected lines. This is the same private channel that `SECURITY.md` gives outside reporters.
3. Fixes it in a temporary private fork of the advisory, adds a deterministic check that fails before the fix, and releases the fix on every affected line.
4. Publishes the advisory with the release and requests a CVE. Only then is a public issue opened, if the follow-up work needs one.
5. Reports the problem to Sidero Labs when Talos Linux is affected too, as `SECURITY.md` says.

## Publishing results

Every round produces a public summary per line: the number of attempts, the ATT&CK techniques tried, the deterministic outcomes, whether the agent ran and how many attempts it made, and the open findings counted by severity.
`harness/summary.py report` turns the summaries of a run into a test report in the format of `heimdallos.github.io/reports` (schema version 1), with two suites per line, one for the deterministic attacks and one for the agent, and a note listing the findings fixed and disclosed so far.
A published advisory is the only source of the description of a finding in a report.

The nightly workflow uploads that report as an artifact.
Publishing it on the site needs a token that may open pull requests in `heimdallos.github.io`; until the organization has one for the stand, a maintainer copies the report there, as the release pipeline does with its reports.

## Alternatives considered

- **Attacking a permanent cluster from the start.** It would be the target already, but our quota has no room for it next to the runners, and a cluster on the workshop cluster shares a network with other tenants. QEMU clusters on runner VMs are isolated without extra work.
- **Only an AI agent.** The agent finds new things but does not repeat itself, so it cannot prove that a fixed problem stays fixed. The deterministic checks do that and give a result every night even without a token.
- **Off-the-shelf scanners only.** kube-hunter, kube-bench and Trivy know Kubernetes but not the machine API, its roles, trustd or the boot path, which are the surfaces HeimdallOS adds. We run kube-hunter as one check among others.
- **Uploading results as plain artifacts.** Artifacts of a public repository can be downloaded by anyone with a GitHub account, so plain results would disclose open vulnerabilities.

## Plan

1. Done with this document: the nightly workflow, the deterministic checks, the agent harness and the public summary.
2. A maintainer adds `CLAUDE_CODE_OAUTH_TOKEN` and the maintainers' public keys to `recipients.txt`.
3. Checks for maintenance mode, the other machine API roles, a KubeSpan cluster and a tampered upgrade image.
4. The long-running stand on a dedicated runner VM with `loop.sh`, together with the scenario runner.
5. Publishing the reports to the site from the stand.
6. A third line when v1.16 appears.

Public reports distinguish a skipped agent from a completed review. Provider failures are failed agent suites; an exhausted time budget is skipped with partial counts. Errors in deterministic attacks are failures, not skipped checks. Detailed transcripts remain encrypted.

Release-candidate rounds also listen for successful completion of the release workflow, because releases created with GITHUB_TOKEN do not emit a new workflow run. The selector accepts only a published prerelease of the newest supported line within that producer run’s time window. Drafts and failed release jobs do not start a stand. A candidate round uses that release tag for both images and records their names in its public summary. Manual replay uses round=rc and release_tag=<published tag>.
