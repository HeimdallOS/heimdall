---
title: Introduce naming modes with a reversible cluster migration
status: accepted
tier: 2
authors: [w3-dualmode]
reviewers: {buyer: independent-agent, security: independent-agent, maintainer: independent-agent, sre: independent-agent}
review-closes: 2026-12-20
supersedes: none
superseded-by: none
---
<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Summary

A fresh HeimdallOS cluster should use HeimdallOS names in its configuration and interfaces. A cluster upgraded from Talos should keep its existing names until its operator chooses to migrate. This proposal adds a checked, reversible migration and preserves access through existing node clients. It also identifies limits: accepting old API names cannot make an arbitrary application understand changed Kubernetes labels, and an unchanged upstream kernel still exposes its old release suffix. The coordinator accepted documented compatibility exceptions and a migration guarantee limited to supported adapters and operator-declared sources. Full clean mode requires the HeimdallOS kernel supplied by w3-kernel.

The coordinator accepted the policy on 13 December 2026. Independent security, SRE, maintainer and buyer reviews accepted the design after the SRE correction recorded below. No mode, migration command, or compatibility result below is implemented by this PR. Command examples describe the proposed interface, not a live run.

# Glossary

- **Compatible mode** writes legacy names to preserve an existing or mixed Talos/HeimdallOS cluster.
- **Clean mode** writes HeimdallOS names. Both modes accept both sets of names at supported node interfaces.
- **COSI** is the controller runtime used for node resources; its type names and namespaces are not Kubernetes API groups and namespaces.
- **Canonical key** is the single internal resource identity used by controllers, regardless of the alias a client uses.
- **Projection** translates an API request or response without creating a second stored resource.
- **Migration plan** is a versioned list of proposed edits, preconditions, blockers, and inverses. Its digest binds approval to that exact list.
- **Source of truth** is the configuration that recreates an object, such as a Git repository, Helm values, or a Cluster API machine template.
- **CAPI** means Cluster API. **SSA** means Kubernetes server-side apply, which records which field manager owns a field.

# Context and problem

The maintainer decision of 13 December 2026 extends the compatibility policy in [PR #90, “What stays, and why”](https://github.com/HeimdallOS/heimdall/pull/90). That PR deliberately preserves machine-readable names while changing presentation. The new requirement also changes machine-readable names on clean installs. [Design 0001](0001-kubectl-node-api.md) supplies the node API foundation; it does not already implement the whole API described there. This design does not change the alias command owned by w3-alias or the client test suite owned by w3-compat.

The patch-series model keeps a Talos tag plus a small HeimdallOS patch series. Go imports and protobuf packages stay unchanged to avoid conflicts on every upstream update. Other identifiers need a boundary translation or a controlled data migration, not a tree-wide replacement.

## Reproducible inventory and evidence

[The generated inventory](0005-naming-inventory.json) records each lexical identifier, its category, source locations, and candidate consumers. [The generator](../../hack/heimdall/inventory-naming.py) reads the committed Git tree with `git archive`; it never executes source code. Its `source_commit` pins the exact snapshot. To reproduce it in a development pod, run `python3 hack/heimdall/inventory-naming.py --revision <source_commit>` and compare stdout with the JSON file. The associated fixture test is `python3 hack/heimdall/test-inventory-naming.py`.

Scope is every regular UTF-8 tracked file, including tests, generated code, documentation, and filename references (line 0). The JSON lists excluded self-generated files and binary/non-UTF-8 files. Namespace declarations under `pkg/machinery/resources` are also collected when their values contain no Talos name. Categories overlap. A string may be an API identifier in one location and prose in another; a classifier is not a Go parser. Computed names and external repositories require follow-up. No raw source lines or credentials are included.

`candidate_dependents` routes review by category. It does **not** claim that each listed client uses each token. Our source locations are evidence of local use; external dependency status remains unverified until the pinned-client tests below run. No Omni server implementation or other BSL code was read.

| Category | Current source anchor | Dependency to verify |
|---|---|---|
| COSI types and namespaces | `pkg/machinery/resources/network/network.go`, resource definitions throughout `pkg/machinery/resources` | Our controllers and resource clients; Sidero talosctl, Terraform, CAPI, talm, Omni-as-client |
| API groups and service-account access | `pkg/machinery/constants/constants.go`, `internal/app/nodeapi/server.go` | Node API clients, Kubernetes RBAC, in-cluster access clients |
| Labels and annotations | `pkg/machinery/constants/constants.go`, Kubernetes controllers | Controllers, CAPI, workload selectors, networking consumers, Omni-as-client |
| Kernel arguments and platform keys | `pkg/machinery/constants/constants.go` | Init, installer, PXE, Terraform/CAPI provisioning, talhelper-generated configuration |
| Files, paths, object names, namespaces | `pkg/kubernetes/inject/serviceaccount.go`, `internal/pkg/cgroup`, client config | Client tools, pods mounting credentials, extensions, runtime tooling |
| Environment variables | `TalosConfigEnvVar` in `pkg/machinery/constants/constants.go` | Sidero talosctl, our clients, Terraform, talm, talhelper |
| Proto packages and Go modules | `api`, `pkg/machinery/api`, `go.mod`, `pkg/machinery/go.mod` | Compiled Go and gRPC clients, including all clients named in the brief |
| gRPC metadata | `pkg/machinery/client/grpc_connection_wrapper.go`, `internal/app/apid/pkg/backend` | `runtime: Talos` routing in existing clients |
| Images and endpoints | constants, machine config defaults, installer/build sources | Installer, provisioning clients, extension and image selection |
| Strings and remaining identifiers | Generated inventory `strings` entries | CLI/log readers, os-release detectors, disk-token readers; unresolved entries need review |

External source evidence, checked 2026-12-13, narrows several dependencies without claiming runtime success:

- The [Terraform provider module manifest](https://github.com/siderolabs/terraform-provider-talos/blob/main/go.mod) directly depends on the Talos and machinery modules. This establishes a source dependency; it does not establish every label or file lookup.
- The [CAPI bootstrap provider contract](https://github.com/siderolabs/cluster-api-bootstrap-provider-talos/blob/main/README.md) names `TalosConfigTemplate`/`TalosConfig`, a `talosVersion` field, and a generated `<cluster>-talosconfig` Secret. Those provider-owned names are outside a node's alias boundary. Renaming them requires provider changes or an explicit clean-mode exception.
- The [talm contract](https://github.com/cozystack/talm/blob/main/README.md) exposes `--talosconfig` and compatibility with upstream configuration. Its local file handling cannot be redirected by changing a node mode.
- Talhelper and Omni-as-client remain candidate dependencies here; pin and inspect their permitted public interfaces before implementation. No Omni server source was inspected.

External runtime coverage belongs to w3-compat. The inventory intentionally retains imports, comments, test fixtures, and strings rather than claiming that every match is a runtime rename. Implementation must give every runtime mapping an explicit disposition: translate, migrate, preserve, or block. A new unclassified runtime identifier blocks clean-mode release. Internal storage keys, legacy-shaped responses to legacy clients, historical managedFields and logs, and user-chosen external artifacts are approved exceptions. Each exception must appear in the naming audit with its scope and reason; it must not excuse a new default emitting an old name.

# Goals and non-goals

Goals:

1. A new cluster emits HeimdallOS names at every agreed user-facing surface, with an audit of exceptions before it can be called clean.
2. Existing and mixed clusters retain their write behaviour across upgrades and reboots.
3. Both name sets address the same node resource and receive equivalent authorization in either mode.
4. Migration either preserves application behaviour and records a reversible change or reports a blocker before changing it.
5. The change remains a bounded patch series with independently testable translation boundaries.

Non-goals:

1. Rename Go modules, generated protobuf packages, or gRPC service method paths. These preserve source and wire compatibility.
2. Implement the node API parity, alias command, or client compatibility matrix in this PR; those are separate workstreams.
3. Rewrite opaque application strings, encrypted Helm releases, inaccessible repositories, or third-party services automatically.
4. Promise zero downtime for immutable workload changes, node renaming, certificate rotation, or arbitrary NetworkPolicy transitions.
5. Replace the upstream package base. The kernel is the approved exception: w3-kernel owns its build and extension ABI; full clean mode requires that verified kernel.

# User stories

1. As a new-cluster operator, I install HeimdallOS and see HeimdallOS names in discovery, generated configuration, boot settings, and node-created objects.
2. As a mixed-cluster operator, I upgrade one node and observe unchanged labels, node identity, and working legacy tools.
3. As an application owner, I inspect a dry-run migration and see each affected selector and its source of truth before approving it.
4. As an incident responder, I resume an interrupted migration or roll back only its recorded changes without overwriting later edits.
5. As a provisioning-tool maintainer, I can address the same node through either resource name without changing authorization or object identity.

# Proposal

## User-facing view

The proposed plugin is `kubectl heimdall migrate-names`; the existing compatibility alias would expose `talosctl migrate-names` through the same implementation. The coordinator approved this entry point; coordinate its registration with w3-alias and keep migration logic in the shared migration package, not in two CLI implementations. The migration plugin is a narrow exception to design 0001's no-plugin goal: plain kubectl can manage individual node actions, but cannot safely plan cross-object and local-file edits on its own.

Proposed UX examples, **illustrative and not terminal evidence**:

```text
$ kubectl heimdall migrate-names plan --context production --output plan.json
Cluster: production (UID 8c42-example)
Nodes: 5 HeimdallOS with naming capability, 1 Talos
Mode: compatible
Edits: 18 supported; 3 source-of-truth changes required
BLOCK node/worker-6: install a naming-capable HeimdallOS build before switching mode
BLOCK deployment/payments: selector originates in Helm release payments; update chart values
BLOCK boot/worker-2: PXE source is outside this cluster; attach a verified replacement
No changes applied. Plan written to plan.json. Exit code: 2

$ kubectl heimdall migrate-names apply --plan plan.json
Refusing plan: worker-6 still runs Talos. No mode changes applied.

$ kubectl heimdall migrate-names apply --plan reviewed-plan.json
Confirm cluster UID 8c42-example and plan SHA256 <digest>: [type both]
Preparing 6 nodes; reconciling approved object edits
Migration migration-7: Completed; 6/6 nodes acknowledge generation 3
Receipt: migration-7.json; encrypted rollback data: migration-7.backup

$ kubectl heimdall migrate-names rollback --receipt migration-7.json
Confirm rollback of migration-7 on cluster UID 8c42-example: [type both]
Checking recorded postconditions before reversing edits
```

`plan` is read-only and exits 0 for an executable plan, 2 for known blockers, and 1 for a scan or transport failure. An incomplete scan is never an executable plan. `apply`, `resume`, and `rollback` exit nonzero for incomplete or conflicting work and print the receipt location. JSON output contains the same status without prompts. Automation uses explicit `--approve-plan-sha256` and `--confirm-cluster-uid`, not a generic `--yes`. Unknown options fail. No command implicitly upgrades nodes.

Local configuration and boot sources are opt-in inputs: `--client-config <path>`, `--boot-manifest <path>`, and `--source-root <path>`. The scanner does not search a home directory or arbitrary network endpoints. A cluster-only plan states that local and external coverage is incomplete. A full completion claim requires those sources or an explicit operator declaration of which sources exist; it cannot prove the absence of an unknown off-cluster reference.

## Design details

### Context and container boundaries

```mermaid
flowchart LR
  O[Operator] -->|inspect and approve plan digest| P[Migration plugin]
  P -->|discovery and conditional patches| K[Kubernetes API]
  P -->|authenticated naming actions| N[HeimdallOS node API]
  P -->|explicit file inputs and atomic replacements| F[Local config and boot sources]
  E[Existing clients] -->|legacy names and gRPC methods| N
  G[Helm GitOps CAPI operators] -->|reconcile source of truth| K
```

```mermaid
flowchart LR
  C[CLI frontend] -->|input paths and credentials| P[internal/app/namingmigration planner]
  P -->|allowlisted observations| A[Kubernetes and node adapters]
  P -->|versioned operations| J[Encrypted local journal]
  X[Executor] -->|CAS edits and receipts| A
  X -->|phase checkpoints| J
  A -->|naming transaction API| N[internal/app/nodeapi]
  N -->|normalize identity and authorize| V[internal/pkg/naming]
  V -->|one canonical key| S[COSI state and controllers]
  N -->|atomic persisted epoch| D[STATE naming-mode.yaml]
```

These are proposed packages. Apply the **outside by default** rule: put aliases in nodeapi, client-facing extensions, and serializers outside upstream Talos code wherever possible. An unavoidable upstream reader hook must be small and explained in its PR; do not distribute a mode branch across every upstream controller. Each implementation PR reports actual inherited/new file counts, conflict risk and the corresponding row of the cost table. CLI frontends depend on `internal/app/namingmigration`, which depends on concrete Kubernetes/node adapters and `internal/pkg/naming`; nodeapi depends on naming, never on migration or the CLI. Naming must not import controllers, nodeapi, or Kubernetes clients. A dependency check in the implementation PR must forbid those reverse imports using `go list` import edges; no new pass-through abstraction or single-implementation interface is needed. Shared public capability types belong in `pkg/machinery`.

### One identity, two accepted names

A generated, reviewed mapping table maps exact legacy and HeimdallOS identifiers to one internal identity. It cannot be a global `strings.Replace`: paths, CA identities, external domains, and arbitrary user values need different treatment. Normalize before authorization, validation, lookup, ownership checks, or watch registration. Normalize selectors and embedded resource references too. Reject a request that supplies both spellings with different values. Preserve resource versions, IDs, phases, owner/finalizer identities, and update conflicts across aliases. No duplicated controllers or storage rows.

The stable internal key may retain an upstream spelling, an explicitly internal exception like the Go module path. Clean-mode persistence must use a serializer that writes the clean spelling and maps back at load. Legacy-shaped responses are only produced for an explicitly legacy interface; otherwise the mode chooses the default presentation. Without this response projection, an old client doing typed decoding can reject a clean type even if its request was accepted.

| Category | Accepted input and clean output | Boundary and limits |
|---|---|---|
| COSI resource types | Accept both suffixes, including `*.talos.dev` and `*.heimdallos.dev`. Default discovery follows mode; legacy requests receive legacy type metadata. | Wrap public resource state and serializers once; translate Get/List/Watch/Create/Update/Destroy/Teardown, definitions, selectors, and references. Underlying controllers use one key. Alias watches share event/version order. |
| COSI namespaces | Names such as `network`, `network-config`, and `runtime` remain unchanged. Map only inventoried Talos-named namespaces. | Do not confuse containerd's `taloscontainers` namespace with COSI namespaces. |
| Kubernetes-style node API groups | Keep existing `node.heimdallos.dev`. Add legacy aliases only for groups actually exposed by a legacy API; do not invent `node.talos.dev` as an upstream contract. | Resource type suffixes are not Kubernetes API groups. Discovery, RBAC resource attributes, and schema references must agree. |
| Labels, annotations, taints | Read exact aliases; compatible writers keep old keys, clean writers use new keys. Conflicting values block migration. | Kubernetes itself does not alias keys. Workload references and every writer must migrate; node request translation cannot fix them. |
| Kernel arguments and platform metadata | Accept each inventoried legacy key and explicit new counterpart, including `talos.config`/`heimdall.config`. Clean boot writers use the new keys. | Apply before early config, platform selection, OAuth and normal config. Equal duplicate values allowed, unequal values fail with key names only. Preserve repeated-key semantics. VMware guestinfo and PXE need their own adapters. |
| Client configuration and environment | Explicit file flag first; then `HEIMDALLCONFIG`, `TALOSCONFIG`, `~/.heimdall/heimdallconfig`, `~/.talos/config`. For an explicitly selected directory, look for `heimdallconfig`, then `talosconfig`. | Fallback only if the higher-priority source is absent, not unreadable or invalid. Never merge credentials implicitly. New writes use `heimdallconfig` and mode-aware legacy export is explicit. Sidero's binary cannot be taught the new filename by a node. |
| Machine configuration | Preserve current schema and unmodified user fields. Add aliases only through versioned decoders for inventoried named fields, including `taloscontainers`. | Do not inject a new config document into configs consumed by Talos. Export a legacy-compatible config before downgrade. Legacy inputs are normalized, not echoed into clean output. |
| Go modules and protobuf | Preserve imports, package names, field numbers, and method paths in both modes. | Explicit developer/wire exceptions. Do not regenerate protobuf names to satisfy a presentation audit. |
| gRPC metadata | Accept `runtime: Talos` and proposed `runtime: HeimdallOS`; canonicalize before routing. New clients use the latter only after capability discovery. | Existing clients can keep sending Talos. Unknown or conflicting values fail; no fallback to another authorization context. |
| Images and endpoints | Clean defaults point to verified HeimdallOS artifacts; compatible configuration keeps pinned values. | Do not rewrite an image or DNS hostname by spelling. Verify digest, signatures, architecture, extensions and ownership. A user-selected upstream image is a disclosed exception or a blocker to strict clean status. |
| Strings, logs and os-release | Human output uses HeimdallOS. Clean log keys and os-release fields use reviewed new names; legacy export is explicit. | Update log collectors and OS detectors first. Historical logs remain historical; logs and public reports redact credentials. |
| Disk tokens, object names and runtime paths | Dedicated migrations below; both readers precede clean writers. | No textual rename of encrypted metadata, running cgroups, active mounts, certificates, or Kubernetes object identity. |

### Mode storage and defaults

Store schema version, `mode: compatible|clean`, epoch, pending transaction ID, prior mode, and last receipt digest in a root-only `naming-mode.yaml` on STATE. Write a temporary file, fsync it, rename atomically, and fsync the directory. Do not put credentials in this file. Load it before any name-writing controller. A corrupt or unsupported record stops affected writers and exposes a recovery error; never guess clean mode.

An absent record on an existing STATE volume means compatible, including upgrades from the previous HeimdallOS release and Talos. A fresh installer selects clean only for a new cluster or a join carrying a verified clean-cluster policy. A fresh node joining a mixed/compatible cluster is compatible despite its empty disk. Without join-policy evidence, the installer must require cluster intent or default compatible. “Fresh install always clean” cannot also safely cover an unknown existing cluster.

The cluster holds a `NamingMigration` transaction and desired policy through nodeapi. The durable node record remains authoritative if Kubernetes is down. Do not use a mutable Kubernetes Node OS label as proof: query every node over an authenticated node API for build provenance and the naming capability/schema. Compare the Kubernetes Node set, control-plane membership, registered/discovered machines, and provisioning inventory. Any unreachable, unaccounted, or non-capable node blocks commit. Nodes joining while a migration holds the cluster lease stay unregistered until admitted against the target epoch. Server-side prepare and commit enforce this even when a client bypasses the plugin.

### Migration phases and reconciliation

The state machine is `Planned -> Prepared -> Applying -> Committing -> Verifying -> Completed`, with explicit `Blocked`, `RollingBack`, and `RolledBack`. An interruption leaves a resumable checkpoint, not an automatic success. No global atomic transaction spans Kubernetes, disks, boot servers, and files.

1. **Scan.** Discover all accessible Kubernetes resource schemas and list objects with pagination. Scan labels/annotations on all returned objects; traverse registered workload/selector adapters, machine configs, Node objects, boot sources, and requested local configs. Check Nodes, Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs, CronJobs, Pods, Services, NetworkPolicies, admission configurations, RBAC, and registered custom resources. An RBAC denial, failed API discovery, unavailable aggregated API, unknown schema containing an old reference, or an opaque source becomes a blocker, not an ignored warning.
2. **Plan.** Produce exact JSON pointers, before/after hashes, object UIDs/resourceVersions, source provenance, ordering, inverse patches, semantic checks, and immutable-object replacement requirements. Redact secrets in the printable plan; keep necessary originals in an encrypted journal. Machine references include boot scripts, URLs, files, embedded configuration, and external variables. Never replace arbitrary text inside Secrets or Helm release storage.
3. **Prepare.** Acquire a renewable cluster Lease; verify plan digest and cluster identity; re-read all preconditions. Suspend or coordinate each external writer using its documented mechanism and record how to resume it. Refuse if its source of truth cannot be updated. Prepare every node durably at one epoch without changing its active mode.
4. **Apply.** Update sources of truth, then reconcile dependents in their approved order. Re-list to detect new references. Use conditional patches and per-object receipts. Edits to runtime objects owned by Helm are temporary only if the approved chart/values update recreates them. Do not modify Helm release Secrets. GitOps and CAPI changes require their source to converge before commit.
5. **Commit.** Revalidate complete membership and capability, then commit the epoch node by node. All nodes already accept both names. Migration-owned bridge keys may coexist temporarily; they are not the steady-state clean output. Keep their owner separate from node-owned keys so normal reconciliation does not remove them early. Loss of a node blocks completion. The Lease coordinates ownership but does not itself fence writes. Node actions reject stale naming epochs, stale executor generations, and receipts from another cluster; takeover follows the protocol below.
6. **Verify and finish.** Require every node's durable acknowledgement, no unresolved old references in the declared scope, healthy control plane, workload readiness, and application-specific probes. Remove only migration-owned bridge data after its consumers no longer need it. Restore external writers and verify another reconciliation cycle before declaring completion.

Migration does not own existing applications: no new ownerReferences are attached to them. The transaction owns only its Lease and non-secret receipts. No finalizer should trap an application deletion; the transaction finalizer only prevents discarding an incomplete recovery record until it has been exported. Forced deletion cannot erase the local or node journal. Controllers reconcile actual state against each checkpoint, re-read after conflicts, and update status only when it changes. ResourceVersion/UID mismatches require replan, not force ownership. Lease expiry alone never authorizes resume or rollback by another executor. Each ownership acquisition increments a durable `executorGeneration`, separate from the naming epoch, using compare-and-swap on the transaction. Every node mutation carries this generation; nodeapi persists the highest generation and rejects older generations before enqueueing and again before applying a side effect. A new owner first completes a fencing barrier on every node; an unreachable node blocks takeover. Per-node mutation queues are serialized so acknowledging a new generation also proves all earlier operations have finished or been rejected.

Kubernetes objects, arbitrary source servers and local files do not natively validate this generation. Their adapters must declare how they exclude the previous writer and establish that every in-flight operation has settled. Automatic takeover is permitted only for adapters with a receiver-enforced generation and acknowledgement barrier. Other adapters require the original executor to stop and durably acknowledge quiescence, or a recovery procedure that proves its process is terminated, its mutation access is revoked, and all accepted operations have reached authoritative completion. A timeout, expired Lease, successful CAS on one object, or a snapshot read does not prove quiescence. If the adapter cannot establish it, the transaction remains Blocked; neither forward edits nor rollback may continue. Local files additionally require an exclusive OS lock held for the entire transaction. Re-read every recorded postcondition after the barrier and replan conflicts before any next mutation. No takeover creates a second transaction implicitly.

### Selector and object hazards

Kubernetes documents [label selector semantics](https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/) and the [additive behaviour of NetworkPolicies](https://kubernetes.io/docs/concepts/services-networking/network-policies/). The ordering and blocking rules below are design consequences of those semantics.

A positive `nodeSelector` can often be moved after new labels are present, but that is not a universal algorithm. Affinity supports AND/OR combinations; `NotIn`, `DoesNotExist`, pod affinity, topology spread, Service selectors, and NetworkPolicy peers can change meaning as soon as a label is added. Taints/tolerations need ordered transitions too. The planner must calculate old and intermediate selected sets against the snapshot and use admission/fencing or a maintenance window where membership could change. If it cannot establish equivalence, it blocks for an explicit replacement plan. A generic replace is forbidden. For NetworkPolicy, unioning old and new rules can broaden access; the network isolation probes must pass at each phase, and unprovable transitions require a maintenance window.

Deployment/StatefulSet immutable selectors and immutable Pods/Jobs require controlled recreation or a blocked plan. Replacements must preserve storage attachment rules and satisfy disruption budgets; changing a selector can otherwise orphan Pods. CRD schemas and webhooks may hide references: only allowlisted adapters can mutate them. An arbitrary custom controller can recreate legacy values forever, so a scan cannot guarantee that it has fixed every possible application.

Kubernetes object names have no alias mechanism. The `talos` Service, `talos-bootstrap-manifests-inventory` ConfigMap, credential volume names and paths, `talos:admin` certificate identities, and `talos-` static manifests each need a dedicated adapter. Create replacement objects and credentials before moving dependents; keep old Service DNS reachable during transition and verify EndpointSlices. Copy bootstrap inventory with ownership checks to prevent duplicate apply or garbage collection. Rotate certificates with overlapping trust and exact RBAC bindings, then revoke old credentials. SSA field-manager changes must transfer approved ownership, not steal fields with force apply. Historical `managedFields` and issued credentials prevent an instantaneous “no Talos anywhere” assertion.

Do not rename live Kubernetes Nodes or etcd members as a cosmetic edit. Existing auto-hostnames covered by #90 remain identity. To reach strict clean output, drain and replace nodes one at a time with new HeimdallOS identities, maintaining etcd quorum, volumes and application availability. A plan that cannot replace a named node blocks strict completion; keeping the old name is an explicit compatibility exception, not hidden success.

For LUKS `talos-tpm2`, add a reader for the new token type first. Back up headers securely, add a verified new unlock path, reboot-test unlock, and only then retire the old token. Rollback restores a tested legacy unlock path before booting Talos. TPM measurements and signed boot artifacts can invalidate keys; spelling changes are not sufficient proof. Cgroups/containerd namespaces and mount paths migrate during drained reboot, not by moving running workloads.

The upstream kernel's `-talos` release suffix is visible in `uname` and `/lib/modules`. Changing only the display breaks module/extension ABI matching; hiding it does not satisfy the requirement. The coordinator assigned the matched HeimdallOS kernel and extension set to w3-kernel. Full clean mode requires its verified kernel capability; the upstream suffix is not an approved clean-mode exception. Earlier reader-only PRs can land with compatible writes before that kernel is ready. This design does not replace kernel build work or claim that its acceptance tests have passed.

## API

Propose `namingmigrations.node.heimdallos.dev/v1alpha1` and per-node naming capability/status via the existing authenticated node API. This requires implementation work in nodeapi; it is not an existing CRD. The server stores transaction state durably; an aggregated view and direct node access refer to the same transaction.

Illustrative resource, not an apply-ready example:

```yaml
apiVersion: node.heimdallos.dev/v1alpha1
kind: NamingMigration
metadata:
  name: migration-7
spec:
  clusterUID: 8c42-example
  targetMode: clean
  planDigest: sha256:<digest>
  expectedEpoch: 2
  action: Prepare
status:
  observedGeneration: 1
  phase: Prepared
  epoch: 3
  conditions:
    - type: Ready
      status: "True"
      reason: AllNodesPrepared
      observedGeneration: 1
      lastTransitionTime: "2026-12-13T00:00:00Z"
      message: All inventoried nodes durably prepared; active mode is unchanged.
```

`targetMode` is an enum; `action` is `Prepare|Commit|Rollback`. Cluster UID, target, plan digest, and expected epoch are immutable after prepare. No default is allowed for destructive action or confirmation identity. Optional fields are additive within v1alpha1. Conditions use positive meanings (`Ready`, `SourcesUpdated`, `NodesAcknowledged`, `ApplicationsHealthy`) with reason and observedGeneration. Status excludes full configurations and credentials.

Publish OpenAPI validation for enums, digest length, bounded strings, and required identifiers. Cross-field/state checks and immutable transitions run server-side in nodeapi because this is an [aggregated API](https://kubernetes.io/docs/concepts/extend-kubernetes/api-extension/apiserver-aggregation/); CRD CEL alone cannot enforce them. Cross-node readiness, health, authorization, and plan digest checks cannot be delegated to schema validation. No admission webhook is proposed, so no webhook failurePolicy is needed. Reject stale generations with Conflict and incomplete membership with a named precondition error.

# Alternatives considered

1. **Rename every constant and generated API.** It gives simple clean output but breaks wire/source compatibility and expands upstream conflicts across controllers and generated files. Boundary translation preserves the patch-series model.
2. **Always emit both sets of names.** Legacy clients can keep finding labels, but clean installs still expose Talos names. It also doubles selectors and introduces conflicting writers. Temporary bridge keys are acceptable only during a recorded migration.
3. **Keep legacy names forever and change presentation only.** This is the #90 approach and the safest immediate release policy, but does not meet the new clean-install requirement.
4. **Rewrite Kubernetes API responses through a universal proxy.** It could conceal old keys from selected clients, but clients use other API endpoints, signed manifests and direct storage too. Authorization, watch identity and source-of-truth ownership become harder, with no guarantee for arbitrary clients.

# Quality attributes

| Attribute | Stimulus and environment | Response and measure | Planned test |
|---|---|---|---|
| Compatibility | Legacy client accesses a clean node | Same resource identity, data, authorization and watch order under both names | `naming-alias-equivalence` |
| Recoverability | Kill executor after each journal write or node commit | Resume reaches the same final state; zero unrecorded mutations | `naming-crash-resume` |
| Application safety | Selector/policy changes in a fixture cluster | Selected endpoint sets and allowed/denied flows remain equal at every permitted intermediate phase | `naming-selector-policy` |
| Security | Unauthorized caller or altered plan submits commit | Zero writes; exact denial or digest mismatch | `naming-auth-fencing` |
| Patch cost | Rebase to next supported upstream tag | No changes to generated protobuf names; reviewed conflict count and touched-file budget | `naming-rebase-audit` |

# Compatibility and upgrade

An upgrade from the previous HeimdallOS release or Talos with existing STATE starts compatible. Rolling upgrades cannot switch the cluster until all nodes report the required capability. An old HeimdallOS build is not sufficient just because its version string says HeimdallOS. A fresh compatible-cluster join inherits compatible mode. Clean nodes keep accepting legacy node requests indefinitely; there is no scheduled alias removal.

| Consumer | Compatible mode target | Clean mode target and limits | Evidence required before release |
|---|---|---|---|
| Our kubectl/node clients | Existing behaviour, both input names | Clean discovery/config by default, explicit legacy projection | Direct and aggregated API contract tests |
| Sidero talosctl | Existing config and gRPC/resource behaviour | Legacy gRPC projection; user supplies its legacy client config | Pinned upstream binary read/write/watch/reboot against both modes |
| Terraform provider | Existing machine config and node lifecycle | Legacy inputs normalized; generated outputs may still contain legacy names | Pinned provider create/read/update/destroy and no perpetual plan diff |
| CAPI providers | Existing templates and lifecycle | Templates and controllers must stop recreating old labels/boot keys | Pinned bootstrap/control-plane provider reconcile, scale and replacement |
| talm | Existing client configuration and resource operations | Explicit legacy client-config export; canonical node reads | Pinned render/apply/diff with no rename drift |
| talhelper | Existing config generation | Its old output remains valid input; cannot promise its generated files use new names | Pinned generation/validation/apply tests |
| Omni-as-client | Existing public client API contract | Legacy API aliases only; no claim about an untested proprietary server | Authorized black-box client operation or public protocol fixture; no BSL inspection |

This table defines acceptance targets, not tested compatibility results. Coordinate exact versions and scenarios with w3-compat; do not edit its matrix here. A node cannot alter an external program's filesystem lookup or emitted YAML. The statement “all clients keep working in both modes” must mean supported node operations, with explicit client setup and integration tests, not that every external client's output becomes HeimdallOS-branded.

Rollback uses the journal's inverse operations in dependency order and compares each current value with the recorded postcondition. If somebody edited it since migration, stop and report a conflict. Restore legacy consumers before removing bridge data. A failed rollback stays resumable and reports nodes still in each mode. Re-running a completed operation is a no-op when its UID, digest, epoch and postconditions match.

Downgrade to Talos requires rollback to compatible **while naming-capable HeimdallOS still runs**. Export a legacy machine/client config; restore boot keys, legacy disk-unlock token, paths, object dependencies and a tested Talos-compatible node identity. Verify etcd and workload health before changing the image. An arbitrary external installer can bypass our refusal, so forced downgrade of a clean node is unsupported and may fail to boot or rename the node. Older HeimdallOS builds also need rollback first. An upgrade after rollback retains compatible mode; it does not automatically repeat migration. Test this full cycle before release.

# Security

## Threat model

Feature: naming migration, design 0005, authored 2026-12-13 by w3-dualmode. Independent security design review accepted the proposal on 2026-12-13; implementation security review is still required; review again at each new adapter/boundary and by 2027-12-13. Actors are operators, namespace users, reconciling controllers, node administrators, and an attacker able to edit a scanned object. Assets are cluster availability, credentials, disk unlock material, workload policy, and the integrity of approved changes. Protection against a malicious cluster administrator is outside scope.

The diagrams above show the boundaries: operator filesystem to executor, executor to Kubernetes, executor to node API, and external source owners to live objects. Inputs are data, never shell or template code. No AI agent is required for scanning or applying a plan; the tool is deterministic and uses no agent tokens. No new listening port, service account, privileged pod, or downloaded binary is needed by the plugin.

Use the caller's credentials. The node API requires administrator authorization for prepare/commit/rollback; normalized aliases receive identical checks. Planning asks for discovery plus `get,list` on each discovered GVR the operator approves. It generates an exact access manifest with API group, resource, scope and verbs; never `*`. Execution adds only required `patch,update` on planned GVRs, `create,delete` for approved replacements, and `get,create,update` for its Lease. Secret reads require explicit adapter opt-in; no blanket Secret list. Refuse partial coverage. The design adds no persistent RBAC binding or escalated service account.

Local output uses mode 0600 and atomic creation, refuses symlinks and unexpected owners, and never overwrites an unrelated file. Encrypt rollback originals to an operator-supplied public key; require a recovery/decryption check before mutation. Store no private key or credentials in Kubernetes status. Public reports contain counts and outcomes only. Cluster UID, per-object UID, digest, epoch and conditional writes bind a plan to its intended targets. The server revalidates node readiness rather than trusting the client's assertions.

| ID | Boundary / STRIDE | Threat | Likelihood / impact | Mitigation and planned proof |
|---|---|---|---|---|
| T1 | Plan to executor / tampering, spoofing | Object or local file injects commands or substitutes target cluster | M/H | Data-only adapters, identity/digest checks; `naming-hostile-input` |
| T2 | Alias to node API / elevation | New spelling bypasses authorization or redaction | M/H | Normalize then authorize; `naming-auth-fencing` |
| T3 | Journal to disk/report / information disclosure | Credentials or LUKS recovery data leak | M/H | Encrypted journal, redacted output, safe file opens; `naming-secret-hygiene` |
| T4 | Kubernetes to workload / denial of service | Stale plan or selector edit disconnects applications | H/H | CAS, fencing, set-equivalence and flow probes; `naming-selector-policy` |
| T5 | Node commit / tampering, repudiation | Replay or partial commit is reported as success | M/H | Durable epoch and receipts, complete acknowledgements; `naming-crash-resume` |
| T6 | Source reconciliation / persistence | Helm/GitOps recreates old references after completion | H/H | Source update and full reconcile verification; `naming-source-convergence` |

Worst-outcome attack paths: credential theft through a journal/report or symlink goes through T3; cluster outage through a stale selector or replayed node commit goes through T4/T5; privilege escalation through aliases goes through T2. All are proposed mitigations, not passed tests. Supply-chain scope is existing pinned clients and signature-verified images; privacy scope includes redacting hostnames/endpoints from public reports. No model or agent executes cluster input. Availability tests cover list limits, lease expiry and reconciliation storms. Independent security review and a hostile-input test pass are acceptance gates.

# Operational readiness

1. **Enable/disable.** Introduce dual readers behind a disabled clean-write feature gate first. Clean installation requires installer intent and the reviewed capability set. Switching an existing cluster requires this transaction; editing a mode file by hand is unsupported. Disabling clean writers requires completed rollback, not deleting the state record.
2. **Rollback/re-enable.** Use inverse operations and epochs as above; re-enable with a fresh plan over current state. No upgrade/downgrade cycle has been run in phase 1. Successful cycle tests are mandatory before the gate becomes a default.
3. **Observe.** Propose `heimdall_naming_mode{mode}`, `heimdall_naming_migration_phase`, duration/error counters, and structured events with transaction ID, epoch, phase, node and reason. Avoid object names as metric labels. The completion SLI is acknowledged nodes / inventoried nodes and verified operations / planned operations; both must be 100%. No wall-clock SLO is promised for operator-controlled source edits.
4. **Outages.** Kubernetes/etcd outage pauses discovery and patches; nodes retain their durable mode. Node API loss blocks prepare/commit acknowledgement. PXE/source unavailability blocks source verification. Lost local journal prevents apply/resume until recovered; a non-secret receipt alone cannot restore secrets. Stop new mutations after loss of the lease; before resume establish the executor-generation/quiescence barriers described above and reconcile every in-flight operation. Never start rollback while a previous writer may still mutate an unfenced source.
5. **Cost.** Scan is O(objects + inspected bytes), with paginated lists (proposed page size 200), bounded concurrency (2), request timeouts (30 seconds), and a configurable total deadline. Plans exceeding 100,000 objects or 100 MiB of plaintext backup data block pending an explicit higher budget. Stream backups to encrypted storage. Kubernetes status is bounded to 256 KiB and uses external receipt digests for larger plans; do not store one giant transaction in etcd. These are initial budgets to measure, not benchmarks.
6. **Failure handling.** Stale UID/digest, incomplete RBAC, conflicting aliases, immutable fields, failed probes, unreachable nodes and source drift are explicit blockers. Recovery instructions accompany the implementation's live-run site pages: inspect receipt, restore connectivity/source, replan conflicts, resume by transaction ID, or roll back. Never advise deleting the journal to clear an error.

# Test plan

The only checks executable in this PR are inventory fixture/reproducibility checks and repository lint/license checks in a dev pod. No QEMU claim is made. The following are implementation acceptance criteria.

| Level | Test | Covers | Pass criterion |
|---|---|---|---|
| Unit | Inventory fixture and pinned regeneration | Inventory provenance | All categories, filename-only refs, binary exclusions, byte-stable output, uncommitted edits excluded |
| Unit | `naming-map-roundtrip` | Story 5, mapping completeness | Every mapped key round-trips; collisions rejected; unmapped runtime keys fail audit |
| Unit | `naming-config-precedence` | Stories 1/2 | Both env/file sets, explicit overrides, invalid higher-priority input, duplicate boot keys behave as specified |
| Unit | `naming-selector-policy` planner | Story 3 | Positive/negative, AND/OR, taints, affinity, topology and immutable cases either prove safe ordering or block |
| Integration | `naming-alias-equivalence` | Stories 2/5 | CRUD/watch/definitions through both names share versions, identity, errors and authorization |
| Integration (envtest plus nodeapi harness) | `naming-auth-fencing` | Stories 3/4/5, T1/T2/T5 | RBAC denial, stale plan, UID reuse, concurrent transactions and stale epoch cause zero unauthorized writes |
| Integration | `naming-secret-hygiene`, `naming-hostile-input` | T1/T3 | No plaintext secret in plan/status/logs; symlink/path injection rejected; recovery key tested |
| Integration | `naming-crash-resume` | Story 4 | Fault after every durable step resumes or reverses without losing concurrent changes; pause executor A before send, let B attempt takeover/rollback, then deliver A: old generation rejected on nodes and unfenced adapters remain Blocked until proven quiescent |
| Cluster/QEMU | `naming-fresh-clean` | Story 1 | Boot, config, labels, discovery and emitted artifacts pass approved naming audit; both clients work |
| Cluster/QEMU | `naming-mixed-upgrade` | Story 2 | Previous HeimdallOS and Talos upgrades preserve legacy writes; one Talos/unreachable node prevents switch |
| Cluster/QEMU | `naming-source-convergence` | Story 3, T6 | Helm/GitOps/CAPI fixtures converge after source changes; no old refs after another reconcile |
| Cluster/QEMU | `naming-selector-policy` runtime | Story 3, T4 | Workload readiness and allowed/denied traffic preserved throughout each supported transition |
| Cluster/QEMU | `naming-rollback-downgrade` | Story 4 | Clean -> compatible -> Talos -> HeimdallOS retains data and unlocks encrypted disks; no unplanned node identity change |
| Cluster/QEMU | `naming-membership-failure` | Stories 2/4 | New join, node death, etcd/API outage and lease expiry block unsafe commit and allow recovery |
| Client integration | Pinned consumer targets above | Story 5 | w3-compat reports each supported operation in both modes; missing evidence stays unverified |

Run QEMU and integration suites only on runners or tenant-heimdall development infrastructure. Schedule one runner job at a time and cancel this work's queued job when a release job waits. Any new scheduled workflow must support workflow_dispatch and be tested by dispatch; cron delivery is not evidence. Deterministic tests never depend on Claude/Copilot credentials. If a future report reviewer uses an agent, it must support both configured providers and a green no-token skip while deterministic checks still run.

## Documentation and public results

Phase 1 adds a design and developer inventory, with no new node/CLI behaviour and no live migration to document. Do not publish the illustrative output as a tutorial or successful report. Implementation ships site pages in linked PRs, written from recorded live runs: mode explanation, clean install, mixed upgrade, migration plan/apply, source adapters, rollback/downgrade, troubleshooting and client-config precedence. Use the docs-rules front matter and tutorial structure; record with asciinema, publish GIFs where useful, and make the commands executable in CI. Each user-facing check gets a sanitized entry via the site's `scripts/import-run.py` and `reports/README.md`, including failed/blocked runs and evidence links. No public migration result exists yet.

# Risks

| Risk | Six-month failure story or assumption | Mitigation or acceptance |
|---|---|---|
| Hidden external writers | GitOps restores legacy selectors a week later | Source provenance and reconciliation tests; unknown writers block clean completion |
| False compatibility promise | Legacy client decodes a clean type or cannot locate a new config file | Explicit legacy response projection/export and pinned-client tests |
| Negative selectors | Adding bridge labels broadens a network rule | Semantic intermediate-state analysis and flow probes; refuse unprovable plans |
| Split mode after outage | Power fails between node commits | Durable prepare/epoch, both readers first, resumable commit and inverse journal |
| Unbootable rollback | New boot keys or token type are unknown to Talos | Restore and boot-test legacy paths before image downgrade |
| Growing patch burden | Every upstream resource edit produces conflicts | Generated boundary map, no proto renames, per-tag conflict audit |
| Kernel/package contradiction | uname still exposes Talos despite a “clean” badge | Block full clean mode until w3-kernel provides the verified kernel and matching extension set |
| Node identity loss | Cosmetic rename detaches volumes or changes etcd membership | Explicit drained replacement plan; retain identity until approved replacement |
| Incomplete scanning | RBAC or opaque CRD hides a reference | Coverage manifest and blocker; no universal completeness claim |

Key assumptions are authenticated capability discovery on every node, access to all declared source owners, a recoverable encrypted journal, and enough capacity to replace immutable workloads/nodes. Validate all four before prepare. None is inferred from a successful Kubernetes list alone.

# Rollout plan

1. Record the coordinator decisions below, resolve independent security/SRE/maintainer/buyer review findings, then merge the design.
2. Start with client configuration readers, then kernel-argument aliases, one PR per category. Keep compatible writes unchanged; put new behaviour outside upstream code where possible. Each PR includes tests and a linked site PR from a recorded live run. Add mapping inventory enforcement and alias/auth/watch tests before clean writers.
3. Add persisted mode and capability in a separate PR, then mode-aware writers by category. Clean defaults apply only to a new cluster declared by installer intent, with the required HeimdallOS kernel. Existing and unknown-cluster joins remain compatible. Run clean and mixed-cluster QEMU acceptance with recorded site docs.
4. Add read-only migration planning and supported source adapters. Publish explicit coverage gaps; unsupported objects stay blockers.
5. Add journaled apply/rollback for a controlled test cluster. Expand to volunteer clusters only after outage/downgrade tests and independent security review.
6. Make clean new-cluster installs default only when all agreed clean surfaces and pinned clients pass. Application probe regression, failed unlock, or mixed acknowledgement triggers a pause and journaled rollback.

## Patch-series cost

These are planning estimates from the source boundaries above, not a measured implementation diff. Count actual changed files and conflicts in each implementation PR; exceeding a range requires review before expanding it.

| Patch | Expected existing files touched | New files | Rebase risk and containment |
|---|---:|---:|---|
| Alias map and public COSI state boundary | 4–8 | 5–10 | Medium/high: resource API adapter semantics; avoid editing every generated type |
| Kernel/client config readers | 8–15 | 4–8 | High: early boot and precedence; keep parser hooks small |
| Persisted mode and capability | 5–10 | 5–10 | High: init order, STATE handling, installer join policy |
| Mode-aware writers and serializers | 15–30 | 8–15 | High: node/Kubernetes controllers, bootstrap, logs and injection; one category per reviewable patch |
| Migration API and plugin | 3–6 | 12–20 | Medium: mostly isolated new code; coordinate nodeapi/alias owners |
| Tests and live documentation | 2–5 | 10–20 | Low upstream risk; substantial validation effort |
| Kernel/extensions, LUKS and identity replacements | Separate estimates required | Separate design gates | High; no hidden inclusion in the small translation patch |

Rough total is 37–74 existing-file touches before the separately gated kernel/storage work; files may overlap across patches. That is already more than a cosmetic patch. If strict naming requires altering hundreds of generated resources or a permanent package fork, stop and revisit the scope with the coordinator rather than silently violating the patch-series model.

# Decisions

The coordinator accepted the decision records below on 2026-12-13; independent role reviews accepted the revised design. Confirmation criteria remain mandatory implementation evidence, not claims of passed runtime tests.

- **D1: one canonical resource identity, boundary aliases.** Replaces a tree-wide rename to preserve upstream compatibility. Confirmation: alias CRUD/watch/auth equivalence passes without duplicate storage/controllers or generated proto edits.
- **D2: persisted node epoch and journaled cluster transaction.** Replaces an untracked mode flag because partial failure spans several stores. Confirmation: fault injection after every checkpoint and full downgrade/re-upgrade pass.
- **D3: explicit coverage and blockers for external sources.** Replaces a promise to rewrite arbitrary applications because some references are opaque or inaccessible. Confirmation: source drift and incomplete-RBAC fixtures block completion. The coordinator accepted this scoped guarantee on 2026-12-13.

D1–D3 are recorded inline to keep the reviewed decisions and their Confirmation criteria together. Acceptance authorizes implementation in the order above; it does not waive any runtime release gate.

# Coordinator decisions

The coordinator accepted the following on 2026-12-13:

1. Documented exceptions are allowed for internal storage keys, legacy-shaped responses to legacy clients, historical managedFields and logs, and user-chosen external artifacts. The naming audit lists each exception; new default output still uses HeimdallOS names.
2. Full clean mode requires the own kernel built by w3-kernel and its matching extension ABI. No kernel suffix exception is permitted for full clean status.
3. Migration guarantees cover supported adapters and operator-declared sources. Unknown or inaccessible declared sources remain blockers; no universal claim is made about arbitrary applications.
4. The narrow kubectl migration plugin exception is approved. The alias entry point shares the same implementation and is coordinated with w3-alias.
5. Clean mode is the default only for a new cluster explicitly declared by installer intent. Existing or unknown clusters remain compatible.
6. Outside by default: prefer nodeapi/extension alias boundaries, minimize inherited Talos changes, and measure each implementation PR against the cost table. Implementation order is client config readers, kernel-argument aliases, persisted mode/capability, writers, migration plugin. Each category gets its own tested PR and live-run documentation.

# Open questions

None at the policy level. Kernel readiness and the acceptance tests are implementation gates, not unanswered policy questions. Adapter coverage is declared per implementation PR; unsupported cases remain blockers rather than receiving speculative automatic rewrites.

# Review log

Author self-review, 2026-12-13: maintainer pass identified the kernel/package conflict and per-category patch cost; security pass added alias normalization before authorization, encrypted journals and epoch fencing; UX pass separated incomplete scans from executable plans and marked examples as proposals. These are author checks, not independent role reviews or evidence of implemented behaviour.

## Review checklist

| Item | Answer and evidence |
|---|---|
| 1. Buyer restated value | Yes; independent buyer restated the value: new clusters use HeimdallOS names while existing clusters retain behaviour until checked, reversible migration |
| 2. Problem and terms clear | Yes in author review; Context and Glossary |
| 3. Plausible non-goals | Yes; Goals and non-goals |
| 4. Alternatives and trade-offs | Yes; four alternatives tied to compatibility and patch cost |
| 5. Measured quality goals | Yes; five planned test criteria, no fabricated benchmark |
| 6. API conventions and sample | Yes in proposal; API sample, enums/conditions/validation; independent design review accepted |
| 7. Reconciliation and ownership | Yes in design; phases specify CAS, lease, receipts, ownerReferences and finalizer limits |
| 8. Upgrade/downgrade/mixed versions | Yes in design; Compatibility and upgrade; tests not yet run |
| 9. Operational readiness | Yes in design; six answers with limits and failure actions |
| 10. Security and threat model | Yes in design; independent security design review accepted; implementation review remains required |
| 11. Chart schema and immutable fields | No chart introduced; immutable workload replacement is explicitly gated |
| 12. Package direction and enforcement | Direction specified; enforcement deferred to implementation, no Go package added here |
| 13. Unnecessary abstractions avoided | Yes; concrete adapters, no speculative interface layer |
| 14. Tests cover stories/failures | Yes as a plan; unit, harness/envtest and QEMU acceptance listed |
| 15. Pre-mortem and assumptions | Yes; Risks and required preflight assumptions |
| 16. Expensive decisions confirmed | Yes; D1–D3 accepted with explicit implementation Confirmation criteria |
| 17. Open questions assigned | Yes; coordinator answered all five questions on 2026-12-13 |
| 18. Major findings resolved | Yes; policy resolved by coordinator decisions and SRE-1 accepted after control pass |

## Independent role review, 2026-12-13

Each reviewer started in a fresh context with this design and the coordinator requirements, without conversation history or other reviewers' output. The roles followed agent-proof role-review. Raw JSON and the original reviewed snapshot are retained in the workspace at `ci/agent-briefs/reviews/w3-dualmode/`; the official merge-findings script validates source evidence against that snapshot. Runtime compatibility, kernel readiness and adapter coverage remain implementation gates, as buyer noted.

| Role | Initial verdict | Findings raised / accepted | Final verdict |
|---|---|---:|---|
| Security | accept | 0 / 0 | accept |
| SRE | accept-with-changes | 1 major / 1 | accept after control pass |
| Maintainer | accept | 0 / 0 | accept |
| Buyer | accept | 0 / 0 | accept |

**SRE-1: lease expiry is not fencing.** Accepted. A delayed request from executor A could previously retain valid transaction identity after executor B resumed or rolled back. Migration phases now define a monotonic executorGeneration, serialized receiver-side mutation queues and an acknowledgement barrier. Adapters that cannot enforce generations must prove previous-writer quiescence and completion of accepted operations before takeover; otherwise they remain Blocked. Operational readiness and fault-injection criteria now cover paused A, B takeover/rollback, and delayed delivery from A. The SRE control pass accepted this correction; no runtime test is claimed by this design review.
