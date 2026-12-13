<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Upstream proposals

This standard-library Python tool discovers Talos Linux changes and proposes
signed cherry-picks for review. It never merges a PR or changes Actions settings.
The initial supported sources are `main` and `release-1.15`, matching the
HeimdallOS line in `tests/redteam/lines.yaml`; its upstream-only 1.14 baseline
is excluded. Extend the branch choices and tag fetch together when adding a line.

Run from the repository root in a clean checkout with Git, Python 3.9+ and `gh`:

```sh
python3 hack/heimdall/upstream/sync.py --branch main --dry-run
python3 hack/heimdall/upstream/sync.py --branch release-1.15
python3 -m unittest discover -s hack/heimdall/upstream -v
```

Run tests in a development pod or CI. The weekly workflow uses GitHub-hosted
runners, so it does not occupy a release runner. Dispatch `branch=all` to process
both sources serially. `dry_run=true` fetches Git refs and writes a local JSON
report, but does not push a branch, open a PR, or create an issue.

Release tags (including prereleases while 1.15 is unreleased upstream) form
separate batches. Untagged release-branch commits form a branch-tip batch.
Main forms a weekly batch. Stable patch IDs and cherry-pick trailers identify
changes already present. The diff from the merge base identifies files changed
by the fork, including deletions and renames. Touching those files means review
is required even when Git can apply the patch.

`skip.yaml` is JSON-compatible YAML. A path policy skips a commit only if every
changed path matches; mixed commits require review. The workflow never imports
upstream CI or branding from a mixed commit. Conflicts that Git cannot resolve
are aborted; their draft records the upstream link and filenames so a maintainer
can apply and resolve them. No unresolved markers are committed to source files.

Each proposal includes a JSON ledger under `state/`. Merged ledgers and the
`upstream-sync/*` remote branches prevent repeat proposals, including closed PRs.
Keep unmerged proposal branches: deleting both a branch and its unmerged ledger
explicitly makes those commits eligible again. An existing batch is immutable;
new main commits after that week's proposal wait for the next weekly batch.
Cherry-picks retain upstream authorship and sign-off and add the committer's
sign-off. No authorship is assigned to the bot for upstream code.

When Actions cannot open PRs, the pushed branch remains and an issue contains
the complete proposal and compare link. The job summary names the setting that
would permit direct PR creation. Retrying reuses the existing PR or issue.
No alternate token is required. For a first human-session run, `gh auth login`
credentials can open the PR directly. No AI agent or AI token is used.

A proposal is not evidence that the upstream change works. Review its diff and
run CI and the `e2e-qemu` workflow before merging code. PRs created with
`GITHUB_TOKEN` do not trigger ordinary PR workflows: dispatch validation
explicitly, and leave the PR open until it has passed. Import finished workflow
runs into the site with `scripts/import-run.py` in `heimdallos.github.io`.
The workflow artifact is the source inventory, not a passing OS test result.
