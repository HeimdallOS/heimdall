<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Patch series: outside by default

HeimdallOS keeps its features outside the Talos source wherever an external service,
system extension, standalone client, cluster add-on, build input or machine
configuration can provide the same behavior. A patch to inherited runtime code is
reserved for a bug fix or a requirement that those interfaces cannot meet.
Repository policy and CI wiring remain an overlay; they are not node features.

The distribution is an upstream release tag plus a reviewed patch series. The
entry path for existing Talos users supplies open services and clients without
changing API identifiers or machine configuration formats. A clean installation
uses HeimdallOS names and artifacts. The separate package base remains a fallback,
not a prerequisite for these moves. User-facing text must use HeimdallOS; machine
identifiers such as `talos.dev`, module paths and configuration keys remain compatible.

## Evidence and limits

This audit covers exactly the 48 first-parent deltas in the w3-sync inventory at
`8c1630f5b09e4c51e73c22f9aab28dd5993e4858`, based on `60990b12d8c5914b9ae0cdfd45632d81d3342342`.
They touch 692 distinct paths; rows overlap, so their file counts must not be added
as if they were distinct. Later changes on main and open PRs #55 and #90 are not
silently included. Each appendix lists every file and its added/deleted lines from
`git diff --numstat --no-renames COMMIT^1 COMMIT`; binary files have no line count.

Upstream activity is measured from 13 September 2026 through upstream main
`322dbaec6899773660400d44b533c0038314f0f7`. A path edit is one commit touching that path;
merge history can count a change again. The cost column sums path edits for each
patch: high at 30 or more, medium at 1–29, low at zero. These are prioritization
proxies, not observed conflict counts or estimates of engineering hours.

The supplied series report initially contained no per-patch replay/conflict history.
A live check in pod dev on 13 December ran `git merge-tree --write-tree` between
the audited source and the upstream main revision above. It exited 0 with tree
`12c62f33b57c43f0daaec74a4c07dd8d29a87876`: the combined series has no textual
merge conflicts against that main snapshot. A second pod check initialized a separate Git index from that upstream revision
and applied each first-parent delta in order with `git apply --3way --cached`.
All 48 applications exited 0 and produced the same final tree. Every patch
therefore has one observed clean replay against this main snapshot. Neither
check proves compilation or runtime compatibility. [Superseded sync proposal #109](https://github.com/HeimdallOS/heimdall/pull/109)
reported a policy stop on the upstream release commit, including workflow files,
`.kres.yaml`, `go.mod`, the version files and generated CLI reference. It explicitly
said “not applied”; it does not prove a Git conflict in any of these 48 patches.
The sync owner must still record replay conflicts against the selected release
tag before using them as a release cost metric. No patch here is claimed to have been
fixed upstream without an identified upstream change.

The decisions below describe target placement. “Keep” means that today's overlay
still needs the change; it does not make a feature exempt from future extraction.
“Drop” applies to superseded design instructions when the series is regenerated,
not to rewriting published Git history.

## Per-patch decisions

| Patch | Change | Files; added/deleted lines | Rebase exposure | Verdict and replacement |
|---|---|---|---|---|
| [01](#patch-01) | `50d9261e3dbe` docs: introduce HeimdallOS as a community fork of Talos Linux (#1) | 16; +938/−169 | Medium; 9 upstream path edits | Shrink: Keep fork identity, licensing and contribution entry points in the overlay; move general community prose to the site. Repository metadata cannot be supplied by a node extension. |
| [02](#patch-02) | `609f1b97c528` docs: add the roadmap and the community meeting schedule (#2) | 2; +70/−1 | Medium; 1 upstream path edits | Move outside: Keep the roadmap and meeting schedule on the site; retain a link in the repository. |
| [03](#patch-03) | `96816c8db859` docs: add governance rules that keep the project community-owned (#3) | 3; +68/−1 | Medium; 1 upstream path edits | Keep as a patch: Repository governance and maintainer rules must accompany the fork. These change no node code. |
| [04](#patch-04) | `ad0df30bf4c9` docs: add the HeimdallOS logo (#4) | 14; +36/−0; 6 binary | Medium; 1 upstream path edits | Move outside: Serve logo assets from the site or brand repository; retain only assets actually used by the build. |
| [05](#patch-05) | `b3267c91d6e5` docs: link the community calendar from the contributing guide and governance (#6) | 3; +4/−3 | Medium; 2 upstream path edits | Shrink: Consolidate calendar links into one community landing page and keep contribution pointers. |
| [06](#patch-06) | `96644f547af1` docs: link the community Telegram chat (#8) | 2; +4/−0 | Medium; 2 upstream path edits | Shrink: Keep one community contact link; remove repeated edits to inherited prose. |
| [07](#patch-07) | `8dbc428f5c95` docs: point calendar links to the meeting page (#9) | 4; +4/−4 | Medium; 3 upstream path edits | Shrink: Fold the corrected meeting destination into the current community overlay. |
| [08](#patch-08) | `4922a0fc35b9` docs(agents): add AGENTS.md and ask contributors to disclose AI use (#11) | 6; +129/−1 | Medium; 2 upstream path edits | Keep as a patch: Agent instructions and disclosure policy apply to this repository; keep generated org conventions outside the OS packages. |
| [09](#patch-09) | `13fdba03ca63` docs(roadmap): describe full-distribution testing, compliance and installation without manual steps (#12) | 1; +30/−4 | Low; 0 upstream path edits | Move outside: Publish the testing and installation roadmap on the site; retain the repository entry link. |
| [10](#patch-10) | `9cb507d025ad` docs(design): manage nodes with kubectl, without talosctl (#14) | 2; +118/−5 | Low; 0 upstream path edits | Move outside: Keep the node API architecture in the external node service repository, with a link here. |
| [11](#patch-11) | `54f9bd0edb40` docs(design): plan the retirement of talosctl (#16) | 1; +12/−0 | Low; 0 upstream path edits | Drop: Superseded design decision: the maintainer now requires a thin alias; preserve the decision in Git history. |
| [12](#patch-12) | `8409c65f859b` docs(design): drop the kubectl plugin, extend the API only (#18) | 1; +11/−18 | Low; 0 upstream path edits | Drop: Superseded no-plugin decision: the current strategy permits a separate kubectl plugin. |
| [13](#patch-13) | `88d5286fce79` ci: scan code and dependencies for known vulnerabilities (#13) | 1; +82/−0 | Low; 0 upstream path edits | Keep as a patch: Repository vulnerability scanning needs repository workflow wiring; it is already outside node code. Security owner maintains it. |
| [14](#patch-14) | `7fd0a504444b` docs(design): drop the talosctl alias (#22) | 2; +3/−4 | Low; 0 upstream path edits | Drop: Superseded no-alias design; the alias is required by the 13 December decision. |
| [15](#patch-15) | `37aad5506d3a` feat(test): generate a feature inventory and report scenario coverage (#27) | 17; +21918/−0 | High; 56 upstream path edits | Shrink: Keep inventory generation and coverage checks outside runtime packages; generate inventories as report artifacts instead of repeatedly patching snapshots. Coordinate with scenarios owner. |
| [16](#patch-16) | `8286834d46a7` feat(talosctl): confirm reset and wipe, refuse resets which break etcd quorum (#26) | 12; +1753/−9 | High; 52 upstream path edits | Move outside: Move reset/wipe confirmation and quorum planning into the separate alias/client package; preserve fail-closed quorum and dry-run tests. Owned by w3-alias. |
| [17](#patch-17) | `91e709f7ba69` feat: design in-cluster discovery and issue its certificate from the machine CA (#33) | 22; +1090/−101 | High; 126 upstream path edits | Shrink: Use external discovery with an explicit endpoint and trust bundle in machine config; replace automatic CA issuance only after bootstrap and certificate rotation are proven. Coordinate with #55 owner. |
| [18](#patch-18) | `c0ae83253ef4` fix: stop contacting Sidero services and linking to Sidero sites by default (#28) | 26; +148/−81 | High; 133 upstream path edits | Shrink: Set service endpoints and image defaults in generated machine config/build inputs; retain only defaults with no configuration hook. Keep API identifiers unchanged. |
| [19](#patch-19) | `b0e02eca7f80` ci(security): scan with the Go release the images use (#30) | 4; +44/−24 | Medium; 14 upstream path edits | Keep as a patch: The scanner must use the build Go version; repository workflow fix, already outside node code. Security owner. |
| [20](#patch-20) | `11b437f84167` ci: build, test, sign and publish releases on our own runners (#35) | 15; +706/−28 | High; 136 upstream path edits | Keep as a patch: Build/sign/publish wiring belongs to this repository and changes no runtime feature. Release owner; do not edit here. |
| [21](#patch-21) | `0af86b3aabce` docs(design): keep talosctl as a thin alias (#36) | 2; +6/−3 | Low; 0 upstream path edits | Move outside: Keep the alias design beside its standalone implementation; link from the repository. w3-alias owns the implementation. |
| [22](#patch-22) | `315f195d0ff8` feat!: remove the Talos hypervisor (#29) | 426; +534/−123929 | High; 2271 upstream path edits | Shrink: Restore dormant upstream source and gate registration, lifecycle hooks, configuration decoding and packaging. Preserve rejection of unsupported VM documents and API calls. See hypervisor acceptance criteria below. |
| [23](#patch-23) | `9e6a014c8e98` ci: add the AI-assisted development process: bot, QA verdicts, edge releases, votes (#39) | 19; +1286/−11 | Medium; 5 upstream path edits | Keep as a patch: Review bots, QA and voting are repository automation outside node code; keep minimal workflow entry points. Their owners handle provider modes. |
| [24](#patch-24) | `e8bb4e4e47b3` ci(licenses): require the Apache-2.0 header on test, CI and AI tooling (#46) | 3; +58/−10 | Low; 0 upstream path edits | Keep as a patch: License enforcement is a repository requirement and cannot be installed as a node extension. |
| [25](#patch-25) | `c728f8665ebd` fix(ci): collect QA verdicts on comments only | 2; +9/−13 | Low; 0 upstream path edits | Keep as a patch: The comment-event filter fixes repository automation; retain until its workflow is replaced. |
| [26](#patch-26) | `b44ed4be430a` docs: publish the test strategy, scenario catalog and release process | 4; +597/−0 | Low; 0 upstream path edits | Move outside: Publish user testing/release guidance on the site; retain contributor process links. Coordinate with release/scenarios owners. |
| [27](#patch-27) | `f3c63eb18a9c` ci: clean up self-hosted runners after every job and every six hours | 4; +404/−0 | Low; 0 upstream path edits | Keep as a patch: Runner hygiene belongs with repository jobs, already outside runtime; release/infrastructure owners maintain it. |
| [28](#patch-28) | `43f3726ea84d` ci(release): keep the ghcr.io login inside the job | 1; +7/−0 | Low; 0 upstream path edits | Keep as a patch: Job-local registry login is a repository CI fix; keep under release ownership. |
| [29](#patch-29) | `420b15f830db` docs(process): set a Go code style and check it with a stricter lint | 22; +1465/−544 | Medium; 1 upstream path edits | Shrink: Keep style and lint policy in repository tooling; move client helper refactors with the alias, retaining tests. Avoid reformatting inherited packages. |
| [30](#patch-30) | `a9dab317b346` docs(process): add code review rules and the evidence behind them | 3; +370/−0 | Low; 0 upstream path edits | Keep as a patch: Code review rules are contributor metadata and must accompany the source repository. |
| [31](#patch-31) | `a73bc372175d` test(verification): model-check the reset quorum check with TLA+ (#81) | 12; +605/−0; 1 binary | Low; 0 upstream path edits | Move outside: Move quorum model and equivalence checks with the standalone destructive-action client; retain CI invocation and published evidence. Coordinate with verification owner. |
| [32](#patch-32) | `beee80b09e31` docs(roadmap): describe what the removed hypervisor put in the base system | 1; +2/−1 | Low; 0 upstream path edits | Move outside: Put the hypervisor exclusion rationale on the site: base-node scope is reduced; optional virtualization belongs in a separately installed extension or cluster add-on. |
| [33](#patch-33) | `ff0fdab2d47c` ci: stop leftover talosctl helpers and keep less build cache on runners | 1; +14/−5 | Low; 0 upstream path edits | Keep as a patch: Runner process/cache cleanup is outside node code and remains the infrastructure owner’s responsibility. |
| [34](#patch-34) | `4a26de6ef51f` feat(test): security stand that attacks the release lines (#41) | 30; +2332/−0; 5 binary | Low; 0 upstream path edits | Keep as a patch: The security stand is external test infrastructure; its repository wiring is needed. Redteam owner handles it. |
| [35](#patch-35) | `03ef434a5a07` ci(kubelet): build ghcr.io/heimdallos/kubelet from signed upstream binaries (#86) | 7; +417/−0; 2 binary | Low; 0 upstream path edits | Move outside: Move the kubelet image recipe and version workflow to image-builder; keep upstream Kubernetes binaries, image tags and provenance. Configure kubelet image through machine config. |
| [36](#patch-36) | `236304aecdd6` feat(nodeapi): manage nodes with kubectl through the node.heimdallos.dev API | 20; +4269/−2 | High; 69 upstream path edits | Move outside: Run nodeapi as an extension service beside apid, replacing direct machined calls with authenticated machine/resource API clients. Provision scoped credentials and preserve delegated authorization; see constraints below. |
| [37](#patch-37) | `c96a0a9c0096` ci(e2e): remove root's leftover talosconfig before the QEMU test | 1; +10/−0 | Low; 0 upstream path edits | Keep as a patch: Removing stale test credentials fixes the external QEMU harness; no runtime fork is needed. |
| [38](#patch-38) | `cac505f7eaa9` feat(api): run ping, traceroute, DNS and HTTP checks from the node | 32; +13808/−880 | High; 181 upstream path edits | Shrink: Move probe execution to an extension with host-network access and required socket capabilities; retain a small authenticated RPC bridge if existing diagnostics API clients must remain compatible. |
| [39](#patch-39) | `4ee19eb1dfe9` ci: cap the build cache while e2e and release jobs run | 5; +142/−45 | Medium; 10 upstream path edits | Keep as a patch: Disk/cache bounds are CI infrastructure fixes outside node code; release owner. |
| [40](#patch-40) | `f6631a6177af` fix(support): write the bundle unencrypted unless the user names recipients | 8; +475/−113 | High; 66 upstream path edits | Move outside: Move bundle encryption policy and tests to the separate client; keep ordinary support collection compatible. Coordinate with w3-alias. |
| [41](#patch-41) | `f189bb9b041a` fix(rotate-ca): print CA fingerprints instead of private keys | 5; +159/−69 | Medium; 8 upstream path edits | Keep as a patch: CA rotation must not print private keys. Retain the bug fix in the existing rotation library until upstream includes it; an add-on cannot change its output. |
| [42](#patch-42) | `77b76205a381` fix(patch): report success only after the node accepts the configuration | 4; +159/−21 | Medium; 1 upstream path edits | Move outside: Move apply-result handling and error tests to the alias client; preserve failure exit status. Coordinate with w3-alias. |
| [43](#patch-43) | `e425fb58ff0c` fix(wipe): check that the device exists, in a dry run too | 7; +473/−12 | Medium; 3 upstream path edits | Move outside: Move device existence and dry-run validation with destructive-action client code; preserve tests. Coordinate with w3-alias. |
| [44](#patch-44) | `a240bc967ab4` fix(k8s): apply node labels when a worker cannot change its taints | 8; +664/−81 | Medium; 22 upstream path edits | Keep as a patch: Node reconciliation must update labels even when taint writes are forbidden; an external controller cannot repair the built-in reconciliation transaction. Retain until upstream fixes it. |
| [45](#patch-45) | `1e8536335f48` feat(imager): build from an image recipe | 6; +309/−0 | High; 123 upstream path edits | Move outside: Resolve recipes in image-builder and invoke the upstream imager with the resolved extension, overlay, kernel-argument and META flags. Preserve recipe IDs and reject conflicting inputs before invoking it. |
| [46](#patch-46) | `a935fb2d3892` test(redteam): encrypt the private stand results to a maintainer | 1; +2/−0 | Low; 0 upstream path edits | Keep as a patch: Encryption recipients are external security-stand configuration; redteam owner maintains them. |
| [47](#patch-47) | `f1de79495439` test(redteam): attack the v1.15.0-heimdall.1 release | 1; +2/−2 | Low; 0 upstream path edits | Keep as a patch: Release-line selection is external security-stand configuration; redteam owner maintains it. |
| [48](#patch-48) | `8c1630f5b09e` fix(upgrade): return when the node is ready; drain and report progress on rollback | 9; +434/−45 | High; 31 upstream path edits | Shrink: Move waiting/progress into the alias; retain the machine-server bug fix until its behavior exists upstream. Coordinate with alias and release owners. |

## Moves and acceptance criteria

Start with the highest measured upstream exposure among movable runtime patches,
then use removable inherited paths as the tie-breaker. The hypervisor deletion is
the largest footprint (426 files), but that alone is not a measured conflict rate.
Keep every move in its own PR and compare the regenerated series at the same base
and target before and after it. Appending a restoring commit to history does not
reduce the historical first-parent patch count; w3-sync must normalize the active
series or report the remaining net delta separately. Do not claim a reduction
from deleting a feature directory while adding an equally large replacement patch.

### Hypervisor exclusion

The current exclusion reduces base-node scope and avoids the new hypervisor's
unstable test surface; optional virtualization belongs in a separately installed
extension or cluster add-on. Retaining dormant upstream code can avoid hundreds
of deletion conflicts. A configuration switch that only prevents starting libvirt
does not preserve current behavior: removed documents are rejected, VM log calls
return Unimplemented, controllers and services are absent, and guest shutdown
must not delay reboot. A build switch must gate all those registration points and
package inputs while leaving generated upstream APIs and source intact.

Before merging: boot the resulting image, check unsupported-document errors and
VM API responses, verify no hypervisor service/socket is started, exercise reboot,
and compare image contents and dependencies. Retain existing regression tests.
No such build switch or successful boot is claimed by this audit.

### Prerequisite: restore inherited licenses without relicensing

The provenance check in [#128](https://github.com/HeimdallOS/heimdall/pull/128)
accepts a restored file only when its bytes occur as a regular file in the pinned
upstream fork point or an ancestor, and prints the matching commit. Other new
source files still require Apache-2.0. Seventeen real-Git regression tests include
unrelated MPL rejection, changed copies, merge-only ancestor files, symlinks and
forged references. Git copy similarity alone is not provenance.

A recorded dev2 probe restored `internal/pkg/libvirt/client.go` (MPL notice) and
`api/machine/hypervisor.proto` (no per-file header) from upstream commit
`60990b12d8c5914b9ae0cdfd45632d81d3342342`; both passed without modification.
The initial audit incorrectly described the proto as carrying an MPL notice.
Its provenance is established by the upstream object. Preserve original bytes
and notices rather than adding Apache notices to inherited files.

### Node API service

`internal/app/machined/pkg/system/services/nodeapi.go` currently injects direct
server handlers, runtime logs and COSI state. The extension needs machine API and
resource API adapters for actions, services, logs and node facts. Its current
credential code reads API secrets, Kubernetes root material and an admin kubeconfig
from local state; a remote resource client cannot be assumed to have that access.
Provision separate serving/client credentials and rotate them without exporting
the machine CA private key. Preserve reader/operator/admin checks, front-proxy
validation, forwarded identity, dry-run, quorum checks and action IDs. Start it
without depending on a healthy Kubernetes API so direct node access survives an
API outage. Verify authorization failures as well as successful kubectl operations.

### Discovery, kubelet and branding

#55 and #90 belong to w3-release until v1.15.0-heimdall.2 is published. Prepare
follow-ups without modifying those branches. External discovery can use an
explicit endpoint and trust bundle. A control-plane static pod must prove cold
bootstrap, endpoint availability before cluster discovery, certificate rotation
and control-plane replacement; a Deployment alone introduces a bootstrap cycle.
Keep discovery storage and identity outside the OS implementation where possible.

The kubelet image build already lives outside runtime packages. Moving its recipe
to image-builder removes repository patch files but saves little runtime rebase
work. Preserve signed upstream binaries, tags and architecture coverage, run the
new workflow manually, then remove old wiring only after a live node uses the image.

Build-time name variables can cover templates, version output and generated help,
but cannot replace arbitrary literal strings automatically. w3-dualmode owns naming
mode design, and w3-alias owns CLI extraction. Share the finding with those owners;
retain compatibility identifiers and wait for #90's release before a follow-up.

### Recipes and diagnostics

An external image-builder wrapper can translate a recipe to existing imager flags;
verify identical resolved extension digests, overlay options, META bytes, kernel
arguments and recipe identity before removing the in-tree adapter. Diagnostics can
run in an extension on the host network, but existing gRPC endpoints still need
an authenticated bridge unless clients are migrated compatibly. Check timeout,
cancellation, interface binding and socket privileges in a live run.

Every user-visible move needs a linked site PR, recorded live evidence and a public
report imported through the site repository's `scripts/import-run.py`. Run lint,
license checks and tests in dev/dev2 or on runners; queue at most one runner job
and yield to release jobs. No runtime move has been validated by this document.

## File-level evidence

### Patch 01

docs: introduce HeimdallOS as a community fork of Talos Linux (#1)

Upstream hot paths: `SECURITY.md` (1); `README.md` (1); `CONTRIBUTING.md` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
1	21	.conform.yaml
0	4	.github/FUNDING.yml
6	9	.github/ISSUE_TEMPLATE/config.yml
9	23	.github/PULL_REQUEST_TEMPLATE.md
28	0	.github/workflows/heimdall-checks.yaml
6	50	AI_POLICY.md
1	1	CODE_OF_CONDUCT.md
56	9	CONTRIBUTING.md
202	0	LICENSES/Apache-2.0.txt
373	0	LICENSES/MPL-2.0.txt
75	0	LICENSING.md
16	0	MAINTAINERS.md
60	42	README.md
8	0	RELICENSING.md
6	10	SECURITY.md
91	0	hack/heimdall/check-licenses.sh
```

### Patch 02

docs: add the roadmap and the community meeting schedule (#2)

Upstream hot paths: `README.md` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
3	1	README.md
67	0	ROADMAP.md
```

### Patch 03

docs: add governance rules that keep the project community-owned (#3)

Upstream hot paths: `README.md` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
59	0	GOVERNANCE.md
1	1	MAINTAINERS.md
8	0	README.md
```

### Patch 04

docs: add the HeimdallOS logo (#4)

Upstream hot paths: `README.md` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
7	0	README.md
23	0	brand/README.md
-	-	brand/heimdallos-glyph-black.png
1	0	brand/heimdallos-glyph-black.svg
-	-	brand/heimdallos-glyph-white.png
1	0	brand/heimdallos-glyph-white.svg
-	-	brand/heimdallos-glyph.png
1	0	brand/heimdallos-glyph.svg
-	-	brand/heimdallos-logo-dark.png
1	0	brand/heimdallos-logo-dark.svg
-	-	brand/heimdallos-logo-light.png
1	0	brand/heimdallos-logo-light.svg
-	-	brand/heimdallos-mark.png
1	0	brand/heimdallos-mark.svg
```

### Patch 05

docs: link the community calendar from the contributing guide and governance (#6)

Upstream hot paths: `CONTRIBUTING.md` (1); `.github/ISSUE_TEMPLATE/config.yml` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
2	2	.github/ISSUE_TEMPLATE/config.yml
1	0	CONTRIBUTING.md
1	1	GOVERNANCE.md
```

### Patch 06

docs: link the community Telegram chat (#8)

Upstream hot paths: `README.md` (1); `.github/ISSUE_TEMPLATE/config.yml` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
3	0	.github/ISSUE_TEMPLATE/config.yml
1	0	README.md
```

### Patch 07

docs: point calendar links to the meeting page (#9)

Upstream hot paths: `README.md` (1); `CONTRIBUTING.md` (1); `.github/ISSUE_TEMPLATE/config.yml` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
1	1	.github/ISSUE_TEMPLATE/config.yml
1	1	CONTRIBUTING.md
1	1	GOVERNANCE.md
1	1	README.md
```

### Patch 08

docs(agents): add AGENTS.md and ask contributors to disclose AI use (#11)

Upstream hot paths: `AI_POLICY.md` (1); `.github/PULL_REQUEST_TEMPLATE.md` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
9	1	.github/PULL_REQUEST_TEMPLATE.md
1	0	.github/copilot-instructions.md
35	0	.github/workflows/heimdall-agents-md.yaml
79	0	AGENTS.md
4	0	AI_POLICY.md
1	0	CLAUDE.md
```

### Patch 09

docs(roadmap): describe full-distribution testing, compliance and installation without manual steps (#12)

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
30	4	ROADMAP.md
```

### Patch 10

docs(design): manage nodes with kubectl, without talosctl (#14)

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
6	5	ROADMAP.md
112	0	docs/design/0001-kubectl-node-api.md
```

### Patch 11

docs(design): plan the retirement of talosctl (#16)

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
12	0	docs/design/0001-kubectl-node-api.md
```

### Patch 12

docs(design): drop the kubectl plugin, extend the API only (#18)

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
11	18	docs/design/0001-kubectl-node-api.md
```

### Patch 13

ci: scan code and dependencies for known vulnerabilities (#13)

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
82	0	.github/workflows/heimdall-security.yaml
```

### Patch 14

docs(design): drop the talosctl alias (#22)

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
1	1	ROADMAP.md
2	3	docs/design/0001-kubectl-node-api.md
```

### Patch 15

feat(test): generate a feature inventory and report scenario coverage (#27)

Upstream hot paths: `Makefile` (56)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
42	0	.github/workflows/heimdall-inventory.yaml
10	0	Makefile
14	0	cmd/talosctl/cmd/inventory.go
26	0	tests/inventory/README.md
280	0	tests/inventory/coverage.go
110	0	tests/inventory/coverage_test.go
162	0	tests/inventory/generate/api.go
445	0	tests/inventory/generate/config.go
287	0	tests/inventory/generate/controllers.go
43	0	tests/inventory/generate/kernel.go
174	0	tests/inventory/generate/main.go
110	0	tests/inventory/generate/resources.go
364	0	tests/inventory/generate/source.go
41	0	tests/inventory/generate/source_test.go
151	0	tests/inventory/generate/talosctl.go
19632	0	tests/inventory/inventory.yaml
27	0	tests/scenarios/example/README.md
```

### Patch 16

feat(talosctl): confirm reset and wipe, refuse resets which break etcd quorum (#26)

Upstream hot paths: `website/content/v1.15/reference/cli.md` (48); `cmd/talosctl/cmd/talos/wipe.go` (3); `cmd/talosctl/cmd/talos/reset.go` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
10	3	cmd/talosctl/cmd/talos/reset.go
78	0	cmd/talosctl/cmd/talos/reset_confirm.go
51	2	cmd/talosctl/cmd/talos/wipe.go
35	0	cmd/talosctl/cmd/talos/wipe_confirm.go
151	0	cmd/talosctl/pkg/talos/destructive/confirm.go
148	0	cmd/talosctl/pkg/talos/destructive/confirm_test.go
220	0	cmd/talosctl/pkg/talos/destructive/facts.go
438	0	cmd/talosctl/pkg/talos/destructive/reset.go
383	0	cmd/talosctl/pkg/talos/destructive/reset_test.go
104	0	cmd/talosctl/pkg/talos/destructive/wipe.go
72	0	cmd/talosctl/pkg/talos/destructive/wipe_test.go
63	4	website/content/v1.15/reference/cli.md
```

### Patch 17

feat: design in-cluster discovery and issue its certificate from the machine CA (#33)

Upstream hot paths: `website/content/v1.15/reference/cli.md` (48); `internal/app/machined/pkg/runtime/v1alpha2/v1alpha2_controller.go` (38); `pkg/machinery/resources/resources.go` (14)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
4	0	cmd/talosctl/cmd/mgmt/gen/config.go
171	0	docs/design/0002-in-cluster-discovery.md
25	2	internal/app/machined/pkg/controllers/cluster/discovery_service.go
59	0	internal/app/machined/pkg/controllers/cluster/discovery_trust.go
84	0	internal/app/machined/pkg/controllers/cluster/discovery_trust_test.go
209	0	internal/app/machined/pkg/controllers/secrets/discovery_service.go
150	0	internal/app/machined/pkg/controllers/secrets/discovery_service_test.go
1	0	internal/app/machined/pkg/runtime/v1alpha2/v1alpha2_controller.go
60	0	pkg/machinery/config/generate/discovery.go
43	0	pkg/machinery/config/generate/discovery_test.go
12	0	pkg/machinery/config/generate/generate_test.go
10	1	pkg/machinery/config/generate/init.go
1	0	pkg/machinery/config/generate/options.go
10	1	pkg/machinery/config/generate/worker.go
8	0	pkg/machinery/constants/discovery_service.go
1	0	pkg/machinery/resources/resources.go
19	1	pkg/machinery/resources/secrets/deep_copy.generated.go
64	0	pkg/machinery/resources/secrets/discovery_service.go
1	1	pkg/machinery/resources/secrets/secrets.go
1	0	pkg/machinery/resources/secrets/secrets_test.go
156	95	tests/inventory/inventory.yaml
1	0	website/content/v1.15/reference/cli.md
```

### Patch 18

fix: stop contacting Sidero services and linking to Sidero sites by default (#28)

Upstream hot paths: `pkg/machinery/constants/constants.go` (60); `pkg/machinery/config/types/runtime/runtime_doc.go` (10); `pkg/machinery/config/types/v1alpha1/testdata/stability/v1.15/overrides-worker.yaml` (6)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
3	1	hack/heimdall/check-licenses.sh
40	3	internal/app/machined/pkg/controllers/cluster/config_test.go
10	3	internal/app/machined/pkg/controllers/cluster/discovery_service_test.go
8	8	pkg/cluster/hydrophone/product.go
3	1	pkg/machinery/config/generate/generate_test.go
4	1	pkg/machinery/config/generate/init.go
4	1	pkg/machinery/config/generate/worker.go
2	2	pkg/machinery/config/types/runtime/runtime_doc.go
3	3	pkg/machinery/config/types/runtime/unattended_install.go
0	5	pkg/machinery/config/types/v1alpha1/testdata/stability/v1.14/base-controlplane.yaml
0	5	pkg/machinery/config/types/v1alpha1/testdata/stability/v1.14/base-worker.yaml
0	5	pkg/machinery/config/types/v1alpha1/testdata/stability/v1.14/overrides-controlplane.yaml
0	5	pkg/machinery/config/types/v1alpha1/testdata/stability/v1.14/overrides-worker.yaml
0	5	pkg/machinery/config/types/v1alpha1/testdata/stability/v1.15/base-controlplane.yaml
0	5	pkg/machinery/config/types/v1alpha1/testdata/stability/v1.15/base-worker.yaml
0	5	pkg/machinery/config/types/v1alpha1/testdata/stability/v1.15/overrides-controlplane.yaml
0	5	pkg/machinery/config/types/v1alpha1/testdata/stability/v1.15/overrides-worker.yaml
4	1	pkg/machinery/config/types/v1alpha1/v1alpha1_discoveryconfig.go
39	1	pkg/machinery/config/types/v1alpha1/v1alpha1_discoveryconfig_test.go
2	2	pkg/machinery/config/types/v1alpha1/v1alpha1_types.go
2	2	pkg/machinery/config/types/v1alpha1/v1alpha1_validation.go
6	1	pkg/machinery/config/types/v1alpha1/v1alpha1_validation_test.go
9	2	pkg/machinery/constants/constants.go
1	1	pkg/machinery/resources/runtime/diagnostic.go
2	2	tests/inventory/inventory.yaml
6	6	tools/sbom-builder/main.go
```

### Patch 19

ci(security): scan with the Go release the images use (#30)

Upstream hot paths: `tools/sbom-builder/go.sum` (7); `tools/sbom-builder/go.mod` (7)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
8	3	.github/workflows/heimdall-security.yaml
15	0	osv-scanner.toml
7	7	tools/sbom-builder/go.mod
14	14	tools/sbom-builder/go.sum
```

### Patch 20

ci: build, test, sign and publish releases on our own runners (#35)

Upstream hot paths: `pkg/machinery/constants/constants.go` (60); `Makefile` (56); `Dockerfile` (12)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
130	0	.github/workflows/heimdall-e2e-qemu.yaml
276	0	.github/workflows/heimdall-release.yaml
16	16	Dockerfile
2	2	Makefile
11	0	hack/heimdall/e2e-local-registry.yaml
36	0	hack/heimdall/e2e-qemu.sh
53	0	hack/heimdall/install-ci-tools.sh
129	0	hack/heimdall/release-notes.sh
29	0	hack/heimdall/retry.sh
4	2	internal/integration/cli/config.go
7	0	internal/integration/cli/image.go
1	1	internal/integration/cli/read.go
2	1	internal/integration/k8s/version.go
8	4	pkg/machinery/constants/constants.go
2	2	pkg/machinery/version/osrelease_test.go
```

### Patch 21

docs(design): keep talosctl as a thin alias (#36)

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
1	1	ROADMAP.md
5	2	docs/design/0001-kubectl-node-api.md
```

### Patch 22

feat!: remove the Talos hypervisor (#29)

Upstream hot paths: `website/content/v1.15/schemas/config.schema.json` (86); `pkg/machinery/config/schemas/config.schema.json` (86); `pkg/machinery/constants/constants.go` (60)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
0	2	.gitattributes
0	353	.github/workflows/ci.yaml
0	139	.github/workflows/integration-hypervisor-aws-arm64-triggered.yaml
0	122	.github/workflows/integration-hypervisor-qemu-triggered.yaml
0	2	.github/workflows/slack-notify-ci-failure.yaml
0	2	.github/workflows/slack-notify.yaml
0	209	.kres.yaml
0	10	Dockerfile
0	73	Makefile
11	1	ROADMAP.md
0	95	api/machine/contentlibrary.proto
0	108	api/machine/hypervisor.proto
0	356	api/resource/definitions/hypervisor/hypervisor.proto
0	5	cmd/talosctl/cmd/docs.go
1	1	cmd/talosctl/cmd/talos/dashboard.go
0	312	cmd/talosctl/cmd/talos/hypervisor.go
0	49	cmd/talosctl/cmd/talos/hypervisor_console.go
0	68	cmd/talosctl/cmd/talos/hypervisor_internal_test.go
0	106	cmd/talosctl/cmd/talos/hypervisor_power.go
0	136	cmd/talosctl/cmd/talos/hypervisor_screenshot.go
0	103	cmd/talosctl/cmd/talos/hypervisor_screenshot_test.go
0	60	cmd/talosctl/cmd/talos/hypervisor_vnc.go
8	53	cmd/talosctl/cmd/talos/logs.go
0	94	cmd/talosctl/cmd/talos/logs_vm_test.go
0	8	go.mod
0	16	go.sum
0	1	go.work
1	9	hack/test/e2e-aws-prepare.sh
0	2	hack/test/extensions-metadata.sh
0	11	hack/test/patches/content-library.yaml
0	18	hack/test/patches/extensions-libvirt.yaml
0	6	hack/test/patches/workload-resources.yaml
0	5	hack/test/tfvars/allow-scheduling-on-control-planes.yaml
2	14	hack/test/tfvars/aws-arm64.jq
0	655	internal/app/contentlibrary/contentlibrary.go
0	1045	internal/app/contentlibrary/contentlibrary_test.go
0	358	internal/app/hypervisord/power.go
0	912	internal/app/hypervisord/power_test.go
0	188	internal/app/hypervisord/screenshot.go
0	143	internal/app/hypervisord/screenshot_limit.go
0	190	internal/app/hypervisord/screenshot_limit_test.go
0	432	internal/app/hypervisord/screenshot_test.go
0	216	internal/app/hypervisord/screenshot_turn_test.go
0	302	internal/app/hypervisord/service.go
0	241	internal/app/hypervisord/service_test.go
0	176	internal/app/hypervisord/stream_test.go
0	144	internal/app/hypervisord/vnc.go
0	292	internal/app/hypervisord/vnc_test.go
33	0	internal/app/machined/internal/server/v1alpha1/v1alpha1_logs_vm_test.go
5	71	internal/app/machined/internal/server/v1alpha1/v1alpha1_server.go
0	727	internal/app/machined/pkg/controllers/hypervisor/cloud_init_iso.go
0	379	internal/app/machined/pkg/controllers/hypervisor/cloud_init_iso_test.go
0	101	internal/app/machined/pkg/controllers/hypervisor/cloud_init_spec.go
0	53	internal/app/machined/pkg/controllers/hypervisor/cloud_init_spec_test.go
0	729	internal/app/machined/pkg/controllers/hypervisor/content_library.go
0	806	internal/app/machined/pkg/controllers/hypervisor/content_library_test.go
0	90	internal/app/machined/pkg/controllers/hypervisor/internal/cpupool/cpupool.go
0	107	internal/app/machined/pkg/controllers/hypervisor/internal/cpupool/cpupool_test.go
0	203	internal/app/machined/pkg/controllers/hypervisor/internal/disks/image.go
0	120	internal/app/machined/pkg/controllers/hypervisor/internal/disks/image_test.go
0	1350	internal/app/machined/pkg/controllers/hypervisor/internal/disks/reconcile.go
0	248	internal/app/machined/pkg/controllers/hypervisor/internal/disks/reconcile_test.go
0	147	internal/app/machined/pkg/controllers/hypervisor/internal/disks/volume.go
0	204	internal/app/machined/pkg/controllers/hypervisor/internal/disks/volume_test.go
0	55	internal/app/machined/pkg/controllers/hypervisor/internal/domain/amd64_platform.go
0	65	internal/app/machined/pkg/controllers/hypervisor/internal/domain/amd64_platform_test.go
0	68	internal/app/machined/pkg/controllers/hypervisor/internal/domain/arm64_platform.go
0	59	internal/app/machined/pkg/controllers/hypervisor/internal/domain/arm64_platform_test.go
0	577	internal/app/machined/pkg/controllers/hypervisor/internal/domain/domain.go
0	185	internal/app/machined/pkg/controllers/hypervisor/internal/domain/domain_test.go
0	51	internal/app/machined/pkg/controllers/hypervisor/internal/domain/platform.go
0	191	internal/app/machined/pkg/controllers/hypervisor/internal/placement/placement.go
0	177	internal/app/machined/pkg/controllers/hypervisor/internal/placement/placement_test.go
0	54	internal/app/machined/pkg/controllers/hypervisor/internal/profile/amd64_profiles.go
0	241	internal/app/machined/pkg/controllers/hypervisor/internal/profile/amd64_profiles_test.go
0	35	internal/app/machined/pkg/controllers/hypervisor/internal/profile/arm64_profiles.go
0	54	internal/app/machined/pkg/controllers/hypervisor/internal/profile/arm64_profiles_test.go
0	128	internal/app/machined/pkg/controllers/hypervisor/internal/profile/profile.go
0	25	internal/app/machined/pkg/controllers/hypervisor/internal/profile/unsupported_test.go
0	125	internal/app/machined/pkg/controllers/hypervisor/internal/volumerequest/copy.go
0	292	internal/app/machined/pkg/controllers/hypervisor/internal/volumerequest/copy_test.go
0	339	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/COPYING
0	502	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/COPYING.LESSER
0	7	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/README.md
0	743	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/basictypes.rng
0	478	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/cputypes.rng
0	11	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/domain.rng
0	9213	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/domaincommon.rng
0	16	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/domainoverrides.rng
0	297	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/networkcommon.rng
0	32	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/nwfilter_params.rng
0	30	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/privatedata.rng
0	278	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/storagecommon.rng
0	204	internal/app/machined/pkg/controllers/hypervisor/testdata/libvirt/sysinfocommon.rng
0	34	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/balloon-disabled.xml
0	34	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/balloon-enabled.xml
0	34	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/balloon-omitted.xml
0	41	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/blank-disk.xml
0	28	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/builtin-host-bios.xml
0	32	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/builtin-host-uefi.xml
0	29	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/builtin-legacy-bios.xml
0	33	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/builtin-legacy-uefi.xml
0	28	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/builtin-omitted-bios.xml
0	32	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/builtin-omitted-uefi.xml
0	28	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/builtin-passthrough-bios.xml
0	32	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/builtin-passthrough-uefi.xml
0	41	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/cdrom-empty.xml
0	42	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/cdrom.xml
0	38	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/cpu-limit.xml
0	42	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/cpu-pinning-limit.xml
0	42	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/cpu-pinning.xml
0	38	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/custom-allow-fallback-and-features-bios.xml
0	42	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/custom-allow-fallback-and-features-uefi.xml
0	33	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/custom-default-fallback-bios.xml
0	37	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/custom-default-fallback-uefi.xml
0	33	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/custom-forbid-fallback-bios.xml
0	37	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/custom-forbid-fallback-uefi.xml
0	32	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/custom-host-model-bios.xml
0	36	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/custom-host-model-uefi.xml
0	32	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/custom-host-passthrough-bios.xml
0	36	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/custom-host-passthrough-uefi.xml
0	34	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/default.xml
0	34	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/escaped-name.xml
0	46	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/interfaces-bridge.xml
0	46	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/interfaces.xml
0	34	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/maximum.xml
0	34	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/minimum.xml
0	30	internal/app/machined/pkg/controllers/hypervisor/testdata/virtualmachinespec/no-disks.xml
0	1371	internal/app/machined/pkg/controllers/hypervisor/virtual_machine.go
0	239	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_cpu_admission_test.go
0	35	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_cpu_pool.go
0	126	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_disk.go
0	2525	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_disk_test.go
0	1125	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_domain_spec.go
0	3063	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_domain_spec_test.go
0	395	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_domain_status.go
0	41	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_placement.go
0	144	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_profile_spec.go
0	223	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_spec.go
0	1398	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_spec_test.go
0	428	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_status.go
0	1539	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_status_test.go
0	4170	internal/app/machined/pkg/controllers/hypervisor/virtual_machine_test.go
0	7	internal/app/machined/pkg/controllers/internal/lifecycle/lifecycle_test.go
0	44	internal/app/machined/pkg/controllers/storage/internal/mutationevidence/policy.go
0	63	internal/app/machined/pkg/controllers/storage/internal/mutationevidence/policy_test.go
0	1019	internal/app/machined/pkg/controllers/storage/storage_pool.go
0	1179	internal/app/machined/pkg/controllers/storage/storage_pool_admission_test.go
0	103	internal/app/machined/pkg/controllers/storage/storage_pool_spec.go
0	153	internal/app/machined/pkg/controllers/storage/storage_pool_spec_test.go
0	981	internal/app/machined/pkg/controllers/storage/storage_pool_test.go
0	1883	internal/app/machined/pkg/controllers/storage/storage_pool_volume.go
0	418	internal/app/machined/pkg/controllers/storage/storage_pool_volume_cleanup.go
0	434	internal/app/machined/pkg/controllers/storage/storage_pool_volume_cleanup_internal_test.go
0	179	internal/app/machined/pkg/controllers/storage/storage_pool_volume_cleanup_test.go
0	349	internal/app/machined/pkg/controllers/storage/storage_pool_volume_internal_test.go
0	2881	internal/app/machined/pkg/controllers/storage/storage_pool_volume_test.go
0	9	internal/app/machined/pkg/runtime/v1alpha1/v1alpha1_sequencer.go
0	30	internal/app/machined/pkg/runtime/v1alpha1/v1alpha1_sequencer_tasks.go
0	103	internal/app/machined/pkg/runtime/v1alpha1/v1alpha1_sequencer_tasks_test.go
0	31	internal/app/machined/pkg/runtime/v1alpha2/v1alpha2_controller.go
0	1	internal/app/machined/pkg/startup/startup.go
0	10	internal/app/machined/pkg/startup/tasks.go
1	16	internal/app/machined/pkg/system/services/machined.go
0	60	internal/app/machined/pkg/system/services/vnc_test.go
1	157	internal/integration/api/log_kind.go
7	46	internal/integration/api/log_kind_containers.go
0	413	internal/integration/api/virtual_machine.go
0	10	internal/integration/base/base.go
0	214	internal/integration/cli/contentlibrary.go
0	63	internal/integration/cli/hypervisor_screenshot.go
0	467	internal/integration/hypervisor/alpine_guest.go
0	246	internal/integration/hypervisor/blank_disk_fixture.go
0	293	internal/integration/hypervisor/contentlibrary.go
0	357	internal/integration/hypervisor/cpu_partition.go
0	114	internal/integration/hypervisor/guest_arch.go
0	19	internal/integration/hypervisor/hypervisor.go
0	122	internal/integration/hypervisor/numa.go
0	193	internal/integration/hypervisor/storage_helpers.go
0	309	internal/integration/hypervisor/storage_pool.go
0	152	internal/integration/hypervisor/suite.go
0	737	internal/integration/hypervisor/virtual_machine_alpine.go
0	203	internal/integration/hypervisor/virtual_machine_blank_disk.go
0	412	internal/integration/hypervisor/virtual_machine_boot.go
0	121	internal/integration/hypervisor/virtual_machine_bridge.go
0	114	internal/integration/hypervisor/virtual_machine_console_format.go
0	211	internal/integration/hypervisor/virtual_machine_cpu_partition.go
0	793	internal/integration/hypervisor/virtual_machine_disk.go
0	615	internal/integration/hypervisor/virtual_machine_domain.go
0	230	internal/integration/hypervisor/virtual_machine_image.go
0	351	internal/integration/hypervisor/virtual_machine_logs.go
0	299	internal/integration/hypervisor/virtual_machine_power.go
0	283	internal/integration/hypervisor/virtual_machine_screenshot.go
0	93	internal/integration/hypervisor/virtual_machine_video.go
49	65	internal/integration/integration_test.go
0	455	internal/pkg/cloudinit/iso.go
0	239	internal/pkg/cloudinit/iso_test.go
0	431	internal/pkg/contentlibrary/cas.go
0	445	internal/pkg/contentlibrary/cas_test.go
0	40	internal/pkg/contentlibrary/staging/staging.go
0	37	internal/pkg/contentlibrary/staging/staging_test.go
0	5	internal/pkg/dashboard/dashboard.go
0	351	internal/pkg/dashboard/vmactions.go
0	240	internal/pkg/dashboard/vmactions_test.go
0	944	internal/pkg/dashboard/vms.go
0	620	internal/pkg/dashboard/vmsmodel.go
0	294	internal/pkg/dashboard/vmsmodel_test.go
0	143	internal/pkg/graphics/png/internal/pngtest/pngtest.go
0	95	internal/pkg/graphics/png/pngscale/pngscale.go
0	232	internal/pkg/graphics/png/pngscale/pngscale_test.go
0	287	internal/pkg/graphics/png/pngstream/decode.go
0	146	internal/pkg/graphics/png/pngstream/encode.go
0	132	internal/pkg/graphics/png/pngstream/pngstream.go
0	385	internal/pkg/graphics/png/pngstream/pngstream_test.go
0	167	internal/pkg/graphics/scale/scale.go
0	200	internal/pkg/graphics/scale/scale_test.go
0	74	internal/pkg/libvirt/client.go
0	166	internal/pkg/libvirt/client_test.go
0	35	internal/pkg/libvirt/domain/alias.go
0	26	internal/pkg/libvirt/domain/alias_test.go
0	763	internal/pkg/libvirt/domain/client.go
0	723	internal/pkg/libvirt/domain/client_test.go
0	568	internal/pkg/libvirt/domain/console.go
0	1008	internal/pkg/libvirt/domain/console_test.go
0	11	internal/pkg/libvirt/domain/export_test.go
0	102	internal/pkg/libvirt/domain/guest_interfaces_test.go
0	85	internal/pkg/libvirt/domain/persistent_test.go
0	165	internal/pkg/libvirt/domain/profile_digest_test.go
0	252	internal/pkg/libvirt/domain/screenshot.go
0	495	internal/pkg/libvirt/domain/screenshot_test.go
0	142	internal/pkg/libvirt/domain/serial_log_test.go
0	325	internal/pkg/libvirt/domain/session_test.go
0	219	internal/pkg/libvirt/domain/vnc.go
0	226	internal/pkg/libvirt/domain/vnc_test.go
0	82	internal/pkg/libvirt/domain/watch.go
0	255	internal/pkg/libvirt/domain/watch_test.go
0	474	internal/pkg/libvirt/storage/client.go
0	503	internal/pkg/libvirt/storage/client_test.go
0	622	internal/pkg/libvirt/storage/copy.go
0	341	internal/pkg/libvirt/storage/copy_operation_test.go
0	645	internal/pkg/libvirt/storage/copy_test.go
0	724	internal/pkg/libvirt/storage/copyowner/collect.go
0	801	internal/pkg/libvirt/storage/copyowner/copyowner_test.go
0	120	internal/pkg/libvirt/storage/copyowner/image.go
0	308	internal/pkg/libvirt/storage/copyowner/publish.go
0	476	internal/pkg/libvirt/storage/copyowner/records.go
0	269	internal/pkg/libvirt/storage/copyowner/stages.go
0	8	internal/pkg/libvirt/storage/export_test.go
0	245	internal/pkg/libvirt/storage/image.go
0	1070	internal/pkg/libvirt/storage/image_test.go
0	275	internal/pkg/libvirt/storage/session_test.go
0	548	internal/pkg/libvirt/storage/volume.go
0	1011	internal/pkg/libvirt/storage/volume_test.go
0	81	internal/pkg/qemuimg/errors.go
0	496	internal/pkg/qemuimg/qemuimg.go
0	571	internal/pkg/qemuimg/qemuimg_test.go
0	257	internal/pkg/seriallogs/seriallogs.go
0	315	internal/pkg/seriallogs/seriallogs_test.go
0	75	internal/pkg/terminal/input.go
0	133	internal/pkg/terminal/input_test.go
0	32	internal/pkg/terminal/output.go
0	69	internal/pkg/terminal/raw.go
0	57	internal/pkg/terminal/raw_linux_test.go
0	50	internal/pkg/terminal/readiness_darwin.go
0	49	internal/pkg/terminal/readiness_poll.go
0	188	internal/pkg/vmconsole/console.go
0	627	internal/pkg/vmconsole/console_test.go
0	135	internal/pkg/vmconsole/terminal_linux_test.go
0	10	internal/pkg/vmvnc/export_test.go
0	193	internal/pkg/vmvnc/vnc.go
0	356	internal/pkg/vmvnc/vnc_test.go
0	2	pkg/machinery/api/api.go
0	653	pkg/machinery/api/machine/contentlibrary.pb.go
0	213	pkg/machinery/api/machine/contentlibrary_grpc.pb.go
0	1630	pkg/machinery/api/machine/contentlibrary_vtproto.pb.go
0	828	pkg/machinery/api/machine/hypervisor.pb.go
0	346	pkg/machinery/api/machine/hypervisor_grpc.pb.go
0	2005	pkg/machinery/api/machine/hypervisor_vtproto.pb.go
0	2708	pkg/machinery/api/resource/definitions/hypervisor/hypervisor.pb.go
0	8560	pkg/machinery/api/resource/definitions/hypervisor/hypervisor_vtproto.pb.go
0	16	pkg/machinery/client/client.go
0	110	pkg/machinery/client/contentlibrary.go
0	6	pkg/machinery/config/config/config.go
0	15	pkg/machinery/config/config/contentlibrary.go
0	13	pkg/machinery/config/config/storage_pool.go
0	261	pkg/machinery/config/config/virtualmachine.go
0	37	pkg/machinery/config/config/virtualmachineprofile.go
0	55	pkg/machinery/config/config_schema_test.go
80	0	pkg/machinery/config/configloader/removed_kinds_test.go
0	20	pkg/machinery/config/container/container.go
54	0	pkg/machinery/config/container/container_volume_test.go
0	79	pkg/machinery/config/container/content_library.go
0	252	pkg/machinery/config/container/content_library_test.go
0	38	pkg/machinery/config/container/storage_pool.go
0	109	pkg/machinery/config/container/storage_pool_test.go
0	17	pkg/machinery/config/container/testdata/storagepool-ambiguous-user-existing.yaml
0	12	pkg/machinery/config/container/testdata/storagepool-existing.yaml
0	13	pkg/machinery/config/container/testdata/storagepool-external.yaml
0	21	pkg/machinery/config/container/testdata/storagepool-independent.yaml
0	12	pkg/machinery/config/container/testdata/storagepool-inline-data.yaml
0	5	pkg/machinery/config/container/testdata/storagepool-missing.yaml
0	14	pkg/machinery/config/container/testdata/storagepool-raw.yaml
0	14	pkg/machinery/config/container/testdata/storagepool-readonly-existing.yaml
0	14	pkg/machinery/config/container/testdata/storagepool-readonly-external.yaml
0	16	pkg/machinery/config/container/testdata/storagepool-shared-backing.yaml
0	10	pkg/machinery/config/container/testdata/storagepool-user-directory.yaml
0	16	pkg/machinery/config/container/testdata/storagepool-user-partition-none.yaml
0	16	pkg/machinery/config/container/testdata/storagepool-user-partition-unsupported.yaml
0	14	pkg/machinery/config/container/testdata/storagepool-user-partition.yaml
0	10	pkg/machinery/config/container/testdata/storagepool-wrong-prefix.yaml
0	22	pkg/machinery/config/container/validate.go
0	84	pkg/machinery/config/container/validate_cpu_partition_test.go
0	156	pkg/machinery/config/container/virtual_machine.go
0	314	pkg/machinery/config/container/virtual_machine_test.go
4	0	pkg/machinery/config/internal/registry/registry.go
55	0	pkg/machinery/config/internal/registry/removed.go
46	0	pkg/machinery/config/internal/registry/removed_test.go
0	1051	pkg/machinery/config/schemas/config.schema.json
0	165	pkg/machinery/config/types/hypervisor/content_library_config.go
0	199	pkg/machinery/config/types/hypervisor/content_library_config_test.go
0	123	pkg/machinery/config/types/hypervisor/deep_copy.generated.go
0	22	pkg/machinery/config/types/hypervisor/enum.go
0	12	pkg/machinery/config/types/hypervisor/hypervisor.go
0	1298	pkg/machinery/config/types/hypervisor/hypervisor_doc.go
0	5	pkg/machinery/config/types/hypervisor/testdata/contentlibraryconfig_existingvolume.yaml
0	5	pkg/machinery/config/types/hypervisor/testdata/contentlibraryconfig_externalvolume.yaml
0	5	pkg/machinery/config/types/hypervisor/testdata/contentlibraryconfig_uservolume.yaml
0	12	pkg/machinery/config/types/hypervisor/testdata/virtualmachineconfig.yaml
0	15	pkg/machinery/config/types/hypervisor/testdata/virtualmachineconfig_console.yaml
0	11	pkg/machinery/config/types/hypervisor/testdata/virtualmachineconfig_cpulimit.yaml
0	35	pkg/machinery/config/types/hypervisor/testdata/virtualmachineconfig_disks.yaml
0	12	pkg/machinery/config/types/hypervisor/testdata/virtualmachineconfig_firmware.yaml
0	32	pkg/machinery/config/types/hypervisor/testdata/virtualmachineconfig_guest.yaml
0	10	pkg/machinery/config/types/hypervisor/testdata/virtualmachineconfig_minimal.yaml
0	18	pkg/machinery/config/types/hypervisor/testdata/virtualmachineconfig_networking.yaml
0	25	pkg/machinery/config/types/hypervisor/testdata/virtualmachineconfig_placement.yaml
0	703	pkg/machinery/config/types/hypervisor/virtual_machine_config.go
0	2059	pkg/machinery/config/types/hypervisor/virtual_machine_config_test.go
0	68	pkg/machinery/config/types/hypervisor/virtual_machine_console.go
0	486	pkg/machinery/config/types/hypervisor/virtual_machine_disk.go
0	107	pkg/machinery/config/types/hypervisor/virtual_machine_firmware.go
0	246	pkg/machinery/config/types/hypervisor/virtual_machine_guest.go
0	224	pkg/machinery/config/types/hypervisor/virtual_machine_networking.go
0	287	pkg/machinery/config/types/hypervisor/virtual_machine_placement.go
0	320	pkg/machinery/config/types/hypervisor/virtual_machine_profile_config.go
0	449	pkg/machinery/config/types/hypervisor/virtual_machine_profile_config_test.go
60	4	pkg/machinery/config/types/runtime/cpu_partition_config.go
58	1	pkg/machinery/config/types/runtime/cpu_partition_config_test.go
1	7	pkg/machinery/config/types/storage/deep_copy.generated.go
2	2	pkg/machinery/config/types/storage/storage.go
0	59	pkg/machinery/config/types/storage/storage_doc.go
0	112	pkg/machinery/config/types/storage/storage_pool_config.go
0	110	pkg/machinery/config/types/storage/storage_pool_config_test.go
0	1	pkg/machinery/config/types/types.go
0	3	pkg/machinery/constants/constants.go
1	1	pkg/machinery/go.mod
0	23	pkg/machinery/hypervisorhelpers/enum.go
0	68	pkg/machinery/hypervisorhelpers/host_id_list.go
0	77	pkg/machinery/hypervisorhelpers/host_id_list_test.go
0	19	pkg/machinery/hypervisorhelpers/hypervisorhelpers.go
0	42	pkg/machinery/hypervisorhelpers/name.go
0	18	pkg/machinery/hypervisorhelpers/power_state.go
0	1286	pkg/machinery/hypervisorhelpers/powerstate_enumer.go
0	20	pkg/machinery/hypervisorhelpers/stop_mode.go
0	30	pkg/machinery/hypervisorhelpers/stop_request.go
0	19	pkg/machinery/hypervisorhelpers/virtual_machine_disk_bus.go
0	17	pkg/machinery/hypervisorhelpers/virtual_machine_disk_format.go
0	17	pkg/machinery/hypervisorhelpers/virtual_machine_disk_type.go
0	82	pkg/machinery/hypervisorhelpers/virtual_machine_enums.go
0	17	pkg/machinery/hypervisorhelpers/virtual_machine_firmware_type.go
0	16	pkg/machinery/hypervisorhelpers/virtual_machine_interface_attachment.go
0	18	pkg/machinery/hypervisorhelpers/virtual_machine_numa_mode.go
0	158	pkg/machinery/hypervisorhelpers/virtual_machine_profile.go
0	70	pkg/machinery/hypervisorhelpers/virtual_machine_profile_test.go
0	40	pkg/machinery/hypervisorhelpers/virtual_machine_video.go
0	158	pkg/machinery/resources/hypervisor/cloud_init.go
0	54	pkg/machinery/resources/hypervisor/cloud_init_test.go
0	102	pkg/machinery/resources/hypervisor/content_library_status.go
0	161	pkg/machinery/resources/hypervisor/content_library_status_test.go
0	279	pkg/machinery/resources/hypervisor/contentlibraryphase_enumer.go
0	145	pkg/machinery/resources/hypervisor/deep_copy.generated.go
0	43	pkg/machinery/resources/hypervisor/disk_source_phases.go
0	15	pkg/machinery/resources/hypervisor/hypervisor.go
0	119	pkg/machinery/resources/hypervisor/redact.generated.go
0	69	pkg/machinery/resources/hypervisor/virtual_machine_cpu_placement.go
0	100	pkg/machinery/resources/hypervisor/virtual_machine_cpu_placement_test.go
0	160	pkg/machinery/resources/hypervisor/virtual_machine_disk_status.go
0	300	pkg/machinery/resources/hypervisor/virtual_machine_disk_status_test.go
0	75	pkg/machinery/resources/hypervisor/virtual_machine_domain_spec.go
0	80	pkg/machinery/resources/hypervisor/virtual_machine_domain_status.go
0	57	pkg/machinery/resources/hypervisor/virtual_machine_domain_status_test.go
0	62	pkg/machinery/resources/hypervisor/virtual_machine_lifecycle.go
0	48	pkg/machinery/resources/hypervisor/virtual_machine_lifecycle_test.go
0	73	pkg/machinery/resources/hypervisor/virtual_machine_power_override.go
0	101	pkg/machinery/resources/hypervisor/virtual_machine_profile_spec.go
0	48	pkg/machinery/resources/hypervisor/virtual_machine_profile_spec_test.go
0	298	pkg/machinery/resources/hypervisor/virtual_machine_spec.go
0	212	pkg/machinery/resources/hypervisor/virtual_machine_spec_test.go
0	94	pkg/machinery/resources/hypervisor/virtual_machine_status.go
0	69	pkg/machinery/resources/hypervisor/virtual_machine_status_test.go
0	18	pkg/machinery/resources/resources.go
1	33	pkg/machinery/resources/storage/deep_copy.generated.go
1	296	pkg/machinery/resources/storage/lvmlogicalvolumetype_enumer.go
2	2	pkg/machinery/resources/storage/storage.go
0	50	pkg/machinery/resources/storage/storage_pool_phases.go
0	60	pkg/machinery/resources/storage/storage_pool_spec.go
0	81	pkg/machinery/resources/storage/storage_pool_status.go
0	110	pkg/machinery/resources/storage/storage_pool_volume_spec.go
0	168	pkg/machinery/resources/storage/storage_pool_volume_status.go
0	244	pkg/machinery/resources/storage/storage_pool_volume_test.go
0	4	pkg/machinery/resources/storage/storage_test.go
0	23	pkg/machinery/resources/testdata/redaction_readable.txt
1	8	pkg/machinery/role/role.go
0	48	pkg/machinery/storagehelpers/name.go
0	10	pkg/machinery/storagehelpers/storagehelpers.go
45	986	tests/inventory/inventory.yaml
0	5	tools/libvirt-schema/go.mod
0	2	tools/libvirt-schema/go.sum
0	329	tools/libvirt-schema/main.go
4	386	website/content/v1.15/reference/cli.md
0	8	website/content/v1.15/reference/configuration/hypervisor/_index.md
0	68	website/content/v1.15/reference/configuration/hypervisor/contentlibraryconfig.md
0	597	website/content/v1.15/reference/configuration/hypervisor/virtualmachineconfig.md
0	149	website/content/v1.15/reference/configuration/hypervisor/virtualmachineprofileconfig.md
0	59	website/content/v1.15/reference/configuration/storage/storagepoolconfig.md
0	1051	website/content/v1.15/schemas/config.schema.json
```

### Patch 23

ci: add the AI-assisted development process: bot, QA verdicts, edge releases, votes (#39)

Upstream hot paths: `.github/ISSUE_TEMPLATE/BUG_REPORT.md` (2); `CONTRIBUTING.md` (1); `.github/PULL_REQUEST_TEMPLATE.md` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
1	1	.github/ISSUE_TEMPLATE/BUG_REPORT.md
1	1	.github/ISSUE_TEMPLATE/FEATURE_REQUEST.md
14	0	.github/PULL_REQUEST_TEMPLATE.md
73	0	.github/workflows/heimdall-bot.yaml
6	2	.github/workflows/heimdall-e2e-qemu.yaml
93	0	.github/workflows/heimdall-edge.yaml
40	0	.github/workflows/heimdall-pr-title.yaml
65	0	.github/workflows/heimdall-qa.yaml
18	5	.github/workflows/heimdall-release.yaml
80	0	.gitvote.yml
24	2	AGENTS.md
1	0	CONTRIBUTING.md
120	0	docs/development-process.md
383	0	hack/heimdall/bot/heimdall_bot.py
86	0	hack/heimdall/bot/test_heimdall_bot.py
86	0	hack/heimdall/edge/pick_edge_commit.py
35	0	hack/heimdall/edge/test_pick_edge_commit.py
118	0	hack/heimdall/qa/qa_verdicts.py
42	0	hack/heimdall/qa/test_qa_verdicts.py
```

### Patch 24

ci(licenses): require the Apache-2.0 header on test, CI and AI tooling (#46)

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
14	0	LICENSING.md
43	10	hack/heimdall/check-licenses.sh
1	0	tests/inventory/README.md
```

### Patch 25

fix(ci): collect QA verdicts on comments only

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
8	12	.github/workflows/heimdall-qa.yaml
1	1	docs/development-process.md
```

### Patch 26

docs: publish the test strategy, scenario catalog and release process

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
77	0	docs/process/ai-assisted-development.md
79	0	docs/process/releases.md
303	0	docs/testing/scenario-catalog.md
138	0	docs/testing/strategy.md
```

### Patch 27

ci: clean up self-hosted runners after every job and every six hours

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
27	0	.github/workflows/heimdall-e2e-qemu.yaml
27	0	.github/workflows/heimdall-release.yaml
60	0	.github/workflows/heimdall-runner-hygiene.yaml
290	0	hack/heimdall/runner-cleanup.sh
```

### Patch 28

ci(release): keep the ghcr.io login inside the job

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
7	0	.github/workflows/heimdall-release.yaml
```

### Patch 29

docs(process): set a Go code style and check it with a stricter lint

Upstream hot paths: `.github/PULL_REQUEST_TEMPLATE.md` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
1	0	.github/PULL_REQUEST_TEMPLATE.md
49	0	.github/workflows/heimdall-lint.yaml
128	0	.golangci-heimdall.yml
5	1	AGENTS.md
1	1	cmd/talosctl/pkg/talos/destructive/confirm.go
84	47	cmd/talosctl/pkg/talos/destructive/reset.go
6	5	cmd/talosctl/pkg/talos/destructive/reset_test.go
8	0	docs/process/ai-assisted-development.md
273	0	docs/process/code-style.md
133	0	hack/heimdall/lint-heimdall.sh
87	30	internal/app/machined/pkg/controllers/secrets/discovery_service.go
69	0	internal/app/machined/pkg/controllers/secrets/discovery_service_test.go
6	1	pkg/machinery/config/generate/discovery.go
26	11	tests/inventory/coverage.go
91	64	tests/inventory/generate/api.go
202	184	tests/inventory/generate/config.go
100	68	tests/inventory/generate/controllers.go
71	37	tests/inventory/generate/main.go
3	22	tests/inventory/generate/resources.go
93	41	tests/inventory/generate/source.go
28	31	tests/inventory/generate/talosctl.go
1	1	tests/inventory/inventory.yaml
```

### Patch 30

docs(process): add code review rules and the evidence behind them

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
1	0	docs/process/ai-assisted-development.md
207	0	docs/process/code-review-evidence.md
162	0	docs/process/code-review.md
```

### Patch 31

test(verification): model-check the reset quorum check with TLA+ (#81)

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
54	0	.github/workflows/heimdall-verify.yaml
-	-	verification/tla/__pycache__/run.cpython-315.pyc
44	0	verification/tla/models.json
16	0	verification/tla/reset-quorum-guard/MC.cfg
16	0	verification/tla/reset-quorum-guard/MC_concurrent_graceful.cfg
16	0	verification/tla/reset-quorum-guard/MC_five_nodes.cfg
16	0	verification/tla/reset-quorum-guard/MC_hunt_concurrent_nongraceful.cfg
16	0	verification/tla/reset-quorum-guard/MC_hunt_failure_during_reset.cfg
16	0	verification/tla/reset-quorum-guard/MC_hunt_registered_dead_member.cfg
71	0	verification/tla/reset-quorum-guard/README.md
140	0	verification/tla/reset-quorum-guard/ResetQuorumGuard.tla
200	0	verification/tla/run.py
```

### Patch 32

docs(roadmap): describe what the removed hypervisor put in the base system

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
2	1	ROADMAP.md
```

### Patch 33

ci: stop leftover talosctl helpers and keep less build cache on runners

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
14	5	hack/heimdall/runner-cleanup.sh
```

### Patch 34

feat(test): security stand that attacks the release lines (#41)

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
234	0	.github/workflows/heimdall-redteam.yaml
246	0	docs/design/0003-security-stand.md
-	-	tests/redteam/__pycache__/lines.cpython-315.pyc
90	0	tests/redteam/agent/run-agent.sh
54	0	tests/redteam/attacker/Dockerfile
43	0	tests/redteam/attacker/entrypoint.sh
22	0	tests/redteam/finding.schema.json
-	-	tests/redteam/harness/__pycache__/checks.cpython-315.pyc
-	-	tests/redteam/harness/__pycache__/common.cpython-315.pyc
-	-	tests/redteam/harness/__pycache__/footholds.cpython-315.pyc
-	-	tests/redteam/harness/__pycache__/summary.cpython-315.pyc
506	0	tests/redteam/harness/checks.py
157	0	tests/redteam/harness/common.py
258	0	tests/redteam/harness/footholds.py
86	0	tests/redteam/harness/probe.sh
127	0	tests/redteam/harness/summary.py
67	0	tests/redteam/lines.py
41	0	tests/redteam/lines.yaml
35	0	tests/redteam/loop.sh
6	0	tests/redteam/prompts/mission-mesh-discovery.md
6	0	tests/redteam/prompts/mission-network.md
6	0	tests/redteam/prompts/mission-reader.md
6	0	tests/redteam/prompts/mission-supply-chain.md
6	0	tests/redteam/prompts/mission-workload.md
30	0	tests/redteam/prompts/system.md
4	0	tests/redteam/recipients.txt
93	0	tests/redteam/round.sh
29	0	tests/redteam/seal.sh
19	0	tests/redteam/stand/down.sh
161	0	tests/redteam/stand/up.sh
```

### Patch 35

ci(kubelet): build ghcr.io/heimdallos/kubelet from signed upstream binaries (#86)

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
156	0	.github/workflows/heimdall-kubelet.yaml
69	0	hack/heimdall/kubelet/Dockerfile
-	-	hack/heimdall/kubelet/__pycache__/kubelet_versions.cpython-315.pyc
-	-	hack/heimdall/kubelet/__pycache__/test_kubelet_versions.cpython-315.pyc
15	0	hack/heimdall/kubelet/iscsiadm
132	0	hack/heimdall/kubelet/kubelet_versions.py
45	0	hack/heimdall/kubelet/test_kubelet_versions.py
```

### Patch 36

feat(nodeapi): manage nodes with kubectl through the node.heimdallos.dev API

Upstream hot paths: `go.mod` (59); `internal/app/machined/pkg/runtime/v1alpha1/v1alpha1_sequencer_tasks.go` (10)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
29	0	.github/workflows/heimdall-e2e-qemu.yaml
10	0	cmd/talosctl/pkg/talos/destructive/reset.go
1	1	go.mod
186	0	hack/heimdall/e2e-nodeapi.sh
1	1	hack/heimdall/e2e-qemu.sh
16	0	internal/app/machined/pkg/runtime/v1alpha1/v1alpha1_sequencer_tasks.go
206	0	internal/app/machined/pkg/system/services/nodeapi.go
373	0	internal/app/nodeapi/actions.go
217	0	internal/app/nodeapi/api.go
240	0	internal/app/nodeapi/auth.go
308	0	internal/app/nodeapi/cluster.go
253	0	internal/app/nodeapi/credentials.go
52	0	internal/app/nodeapi/discovery.go
56	0	internal/app/nodeapi/errors.go
260	0	internal/app/nodeapi/kinds.go
433	0	internal/app/nodeapi/local.go
182	0	internal/app/nodeapi/register.go
786	0	internal/app/nodeapi/server.go
553	0	internal/app/nodeapi/server_internal_test.go
107	0	internal/app/nodeapi/table.go
```

### Patch 37

ci(e2e): remove root's leftover talosconfig before the QEMU test

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
10	0	hack/heimdall/e2e-qemu.sh
```

### Patch 38

feat(api): run ping, traceroute, DNS and HTTP checks from the node

Upstream hot paths: `website/content/v1.15/reference/api.md` (98); `website/content/v1.15/reference/cli.md` (48); `internal/app/machined/internal/server/v1alpha1/v1alpha1_server.go` (21)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
1	0	api/buf.gen.yaml
303	0	api/heimdall/diagnostics/diagnostics.proto
120	0	cmd/talosctl/cmd/talos/diag.go
165	0	cmd/talosctl/cmd/talos/diag_http.go
137	0	cmd/talosctl/cmd/talos/diag_ping.go
107	0	cmd/talosctl/cmd/talos/diag_resolve.go
136	0	cmd/talosctl/cmd/talos/diag_test.go
138	0	cmd/talosctl/cmd/talos/diag_traceroute.go
110	0	hack/heimdall/record-diag-demo.sh
36	0	internal/app/diagnostics/bind_linux.go
22	0	internal/app/diagnostics/bind_other.go
370	0	internal/app/diagnostics/diagnostics_test.go
488	0	internal/app/diagnostics/httpcheck.go
225	0	internal/app/diagnostics/httpcheck_test.go
392	0	internal/app/diagnostics/icmp.go
59	0	internal/app/diagnostics/nameservers.go
307	0	internal/app/diagnostics/ping.go
267	0	internal/app/diagnostics/resolve.go
185	0	internal/app/diagnostics/resolve_test.go
216	0	internal/app/diagnostics/service.go
391	0	internal/app/diagnostics/traceroute.go
3	0	internal/app/machined/internal/server/v1alpha1/v1alpha1_server.go
6	0	internal/app/machined/pkg/system/services/machined.go
236	0	internal/integration/api/diagnostics.go
2	0	pkg/machinery/api/api.go
2141	0	pkg/machinery/api/heimdall/diagnostics/diagnostics.pb.go
279	0	pkg/machinery/api/heimdall/diagnostics/diagnostics_grpc.pb.go
6135	0	pkg/machinery/api/heimdall/diagnostics/diagnostics_vtproto.pb.go
16	0	pkg/machinery/client/diagnostics.go
267	4	tests/inventory/inventory.yaml
304	876	website/content/v1.15/reference/api.md
244	0	website/content/v1.15/reference/cli.md
```

### Patch 39

ci: cap the build cache while e2e and release jobs run

Upstream hot paths: `hack/test/e2e-qemu.sh` (10)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
14	19	.github/workflows/heimdall-e2e-qemu.yaml
18	18	.github/workflows/heimdall-release.yaml
10	8	hack/heimdall/runner-cleanup.sh
91	0	hack/heimdall/setup-builder.sh
9	0	hack/test/e2e-qemu.sh
```

### Patch 40

fix(support): write the bundle unencrypted unless the user names recipients

Upstream hot paths: `go.mod` (59); `cmd/talosctl/cmd/talos/support.go` (3); `internal/integration/cli/support.go` (2)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
3	1	.github/ISSUE_TEMPLATE/BUG_REPORT.md
23	77	cmd/talosctl/cmd/talos/support.go
81	0	cmd/talosctl/cmd/talos/support_encryption.go
159	0	cmd/talosctl/pkg/talos/bundlecrypt/bundlecrypt.go
154	0	cmd/talosctl/pkg/talos/bundlecrypt/bundlecrypt_test.go
2	2	go.mod
24	12	internal/integration/cli/support.go
29	21	tests/inventory/inventory.yaml
```

### Patch 41

fix(rotate-ca): print CA fingerprints instead of private keys

Upstream hot paths: `pkg/rotate/pki/talos/talos.go` (4); `pkg/rotate/pki/kubernetes/kubernetes.go` (3); `pkg/rotate/pki/etcd/etcd.go` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
1	13	pkg/rotate/pki/etcd/etcd.go
68	0	pkg/rotate/pki/internal/helpers/ca_summary.go
83	0	pkg/rotate/pki/internal/helpers/ca_summary_test.go
2	25	pkg/rotate/pki/kubernetes/kubernetes.go
5	31	pkg/rotate/pki/talos/talos.go
```

### Patch 42

fix(patch): report success only after the node accepts the configuration

Upstream hot paths: `cmd/talosctl/cmd/talos/patch.go` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
12	8	cmd/talosctl/cmd/talos/patch.go
69	0	cmd/talosctl/pkg/talos/helpers/apply_error.go
65	0	cmd/talosctl/pkg/talos/helpers/apply_error_test.go
13	13	tests/inventory/inventory.yaml
```

### Patch 43

fix(wipe): check that the device exists, in a dry run too

Upstream hot paths: `cmd/talosctl/cmd/talos/wipe.go` (3)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
6	0	cmd/talosctl/cmd/talos/wipe.go
59	0	cmd/talosctl/cmd/talos/wipe_devices.go
113	0	cmd/talosctl/pkg/talos/destructive/devices.go
134	0	cmd/talosctl/pkg/talos/destructive/devices_api.go
116	0	cmd/talosctl/pkg/talos/destructive/devices_test.go
33	0	cmd/talosctl/pkg/talos/destructive/wipe.go
12	12	tests/inventory/inventory.yaml
```

### Patch 44

fix(k8s): apply node labels when a worker cannot change its taints

Upstream hot paths: `internal/app/machined/internal/server/v1alpha1/v1alpha1_server.go` (21); `internal/app/machined/pkg/controllers/k8s/node_apply.go` (1)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
2	0	internal/app/machined/internal/server/v1alpha1/v1alpha1_server.go
41	0	internal/app/machined/internal/server/v1alpha1/v1alpha1_taint_warning.go
80	0	internal/app/machined/internal/server/v1alpha1/v1alpha1_taint_warning_internal_test.go
10	80	internal/app/machined/pkg/controllers/k8s/node_apply.go
214	0	internal/app/machined/pkg/controllers/k8s/node_apply_sync.go
148	0	internal/app/machined/pkg/controllers/k8s/node_apply_sync_internal_test.go
168	0	internal/integration/api/node-taints-worker.go
1	1	tests/inventory/inventory.yaml
```

### Patch 45

feat(imager): build from an image recipe

Upstream hot paths: `go.mod` (59); `go.sum` (50); `Dockerfile` (12)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
5	0	Dockerfile
154	0	cmd/installer/cmd/imager/recipe.go
143	0	cmd/installer/cmd/imager/recipe_test.go
4	0	cmd/installer/cmd/imager/root.go
1	0	go.mod
2	0	go.sum
```

### Patch 46

test(redteam): encrypt the private stand results to a maintainer

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
2	0	tests/redteam/recipients.txt
```

### Patch 47

test(redteam): attack the v1.15.0-heimdall.1 release

Upstream hot paths: No touched path changed in the measured window.

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
2	2	tests/redteam/lines.yaml
```

### Patch 48

fix(upgrade): return when the node is ready; drain and report progress on rollback

Upstream hot paths: `internal/app/machined/internal/server/v1alpha1/v1alpha1_server.go` (21); `cmd/talosctl/cmd/talos/upgrade.go` (7); `cmd/talosctl/cmd/talos/reboot.go` (2)

Conflict evidence: this patch applied cleanly in the sequential three-way replay onto the recorded upstream main (pod dev, 13 December, exit 0). No earlier per-patch replay history was supplied.

Files and line counts (`added removed path`; `-` means binary):

```text
4	0	.golangci-heimdall.yml
1	1	cmd/talosctl/cmd/talos/reboot.go
4	33	cmd/talosctl/cmd/talos/rollback.go
129	0	cmd/talosctl/cmd/talos/rollback_run.go
1	1	cmd/talosctl/cmd/talos/upgrade.go
109	0	cmd/talosctl/pkg/talos/action/ready.go
127	0	cmd/talosctl/pkg/talos/action/ready_internal_test.go
5	2	internal/app/machined/internal/server/v1alpha1/v1alpha1_server.go
54	8	tests/inventory/inventory.yaml
```
