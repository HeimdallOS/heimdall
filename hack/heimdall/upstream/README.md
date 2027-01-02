<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Upstream patch series

HeimdallOS keeps an upstream release as its base and carries a patch series on
top. The kernel, siderolabs/pkgs, default kubelet image and talosctl stay upstream.
Open services, fixes and public checks provide the HeimdallOS additions.

`base.json` records the current base. Initially it is the untagged fork point
60990b12d8c5914b9ae0cdfd45632d81d3342342. The coordinator chose to keep that base
until stable v1.15.0; prereleases are never selected. Stable tags are processed
in numeric patch order on release-1.15. New minor lines require a policy change.

From a full checkout with Git, Python 3.9+ and a configured Git identity:

```sh
python3 hack/heimdall/upstream/sync.py --branch main --dry-run
python3 hack/heimdall/upstream/sync.py --branch release-1.15 --dry-run
python3 -m unittest discover -s hack/heimdall/upstream -v
```

Run tests in a development pod or CI. A main trial fetches upstream main and
replays the current series in a temporary worktree. It never pushes branches or
creates PRs. After a conflict it omits that patch and continues, marking later
applications `clean-after-omission`: their dependency assumptions need review.
A clean trial proves applicability, not correctness or a bootable OS.

The JSON report lists every patch, original commit-message rationale, files,
file count, provenance and outcome. `cost_order` sorts by files touched; the
Markdown report uses that order too. Files can occur in several patches, so the
sum of per-patch counts differs from the distinct-file total. Merge deltas
preserve merge resolutions without counting topic commits twice. After a new
base is merged, inventory follows the parent containing that versioned base.

Identical stable patch IDs identify local patches already supplied upstream.
Other drops require an exact commit and reason in skip.yaml. No upstream path
is excluded: the complete upstream tag remains the base. Empty picks without
patch-ID evidence require review rather than being called upstream fixes.

Omitting dry-run on release-1.15 publishes `heimdall/<tag>` and a draft PR.
Real replay stops at the first conflict; later patches are listed as blocked.
The branch and ledger are immutable. Retrying recovers a missing PR from the
branch ledger and reuses existing proposals, including closed ones. Do not
remove an unmerged candidate branch unless intentionally resetting that tag.
A complete replay advances base.json on the candidate only; main advances only
when a maintainer merges the proposal. The bot never merges it.

If GitHub refuses the push, the run fails with the message from git and saves
the candidate as `upstream-series.bundle` next to the reports. An upstream
release can change files under `.github/workflows`, and GITHUB_TOKEN may not
push those. Download the artifact of the run and push the branch with your own
credentials, here for v1.15.1:

```sh
git fetch https://github.com/siderolabs/talos.git refs/tags/v1.15.1
git fetch upstream-series.bundle HEAD
git push origin FETCH_HEAD:refs/heads/heimdall/v1.15.1
```

Then dispatch the workflow with branch=release-1.15 and dry_run=false. It finds
the branch, opens the draft PR and runs the checks.

Candidate checks first run the repository DCO/license check, then dispatch
build-and-test and e2e-qemu serially. Missing author sign-offs are reported;
the bot never invents another author's attestation. A missing
workflow, failure or waiting release leaves the proposal draft with the exact
result. Build-and-test supplies the CLI build and unit tests; e2e builds OS
images and boots QEMU. An existing successful run for the same candidate SHA is
reused. The bot yields its queued job when a release waits. GITHUB_TOKEN needs
contents/pull-requests write and actions write for explicit validation dispatch;
PRs created with that token do not trigger ordinary PR workflows. No AI token,
secret or external credential is needed.

The weekly workflow discovers stable tags and also runs a main trial. Dispatch
branch=main,dry_run=true for a trial alone. Results are public in its summary
and downloadable JSON/Markdown artifact. Import actual workflow evidence into
the site with scripts/import-run.py in the site repository; never count a
successful replay as a passing OS test.
