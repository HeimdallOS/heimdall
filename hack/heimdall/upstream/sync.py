#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Propose upstream changes without merging or changing repository settings."""

import argparse
import datetime
import fnmatch
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile

UPSTREAM = "https://github.com/siderolabs/talos"
STATE = "hack/heimdall/upstream/state"


def command(*args, cwd=None, input=None, check=True):
    return subprocess.run(args, cwd=cwd, input=input, text=True,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                          timeout=600, check=check)


def git(*args, cwd=None, input=None):
    return command("git", *args, cwd=cwd, input=input).stdout.strip()


def read_json_yaml(path):
    # JSON is a YAML subset, so the policy needs no third-party parser.
    return json.loads("\n".join(line for line in Path(path).read_text().splitlines()
                                if not line.startswith("#")))


def patch_id(commit, cwd=None):
    patch = git("show", "--pretty=format:", "--no-ext-diff", commit, cwd=cwd)
    result = git("patch-id", "--stable", input=patch, cwd=cwd)
    return result.split()[0] if result else None


def changed_files(commit, cwd=None):
    return git("diff-tree", "--root", "--no-commit-id", "--name-only", "-r",
               "--no-renames", commit, cwd=cwd).splitlines()


def skip_reason(sha, paths, policy):
    if sha in policy["commits"]:
        return policy["commits"][sha]
    reasons = []
    for path in paths:
        matches = [rule["reason"] for rule in policy["paths"]
                   if fnmatch.fnmatchcase(path, rule["pattern"])]
        if not matches:
            return None
        reasons.extend(matches)
    return "; ".join(sorted(set(reasons))) if paths else None


def classify(sha, paths, known, patches, changed, policy, cwd=None):
    if sha in known or patch_id(sha, cwd) in patches:
        return "already-present", "ancestor, cherry-pick trailer, or stable patch-id"
    reason = skip_reason(sha, paths, policy)
    if reason:
        return "skipped", reason
    overlap = set(paths) & changed
    protected = [p for p in paths if any(fnmatch.fnmatchcase(p, r["pattern"])
                                        for r in policy["paths"])]
    if overlap or protected:
        return "conflict", "Review fork or policy paths: " + ", ".join(sorted(overlap | set(protected)))
    return "clean", "no overlap with files changed since the fork point"


def proposed_commits(base):
    """Keep the ledger on both merged and pending branches, including closed PRs."""
    refs = [base] + git("for-each-ref", "--format=%(refname)",
                       "refs/remotes/origin/upstream-sync/").splitlines()
    known = set()
    for ref in refs:
        for path in git("ls-tree", "-r", "--name-only", ref, "--", STATE).splitlines():
            record = json.loads(git("show", f"{ref}:{path}"))
            known.update(row["sha"] for row in record["commits"])
    return known


def inventory(base, upstream, policy):
    fork = git("merge-base", base, upstream)
    changed = set(git("diff", "--name-only", "--no-renames", fork, base).splitlines())
    local = git("rev-list", "--no-merges", f"{fork}..{base}").splitlines()
    patches = {patch_id(sha) for sha in local} - {None}
    trailers = git("log", "--format=%B", f"{fork}..{base}")
    known = set(re.findall(r"\(cherry picked from commit ([0-9a-f]{40})\)", trailers))
    proposed = proposed_commits(base)
    rows = []
    for sha in git("rev-list", "--reverse", "--topo-order", f"{base}..{upstream}").splitlines():
        paths = changed_files(sha)
        status, reason = classify(sha, paths, known, patches, changed, policy)
        if sha in proposed:
            status, reason = "already-proposed", "recorded in an existing proposal ledger"
        parents = git("rev-list", "--parents", "-n", "1", sha).split()
        if len(parents) > 2 and status not in ("already-present", "already-proposed"):
            status, reason = "conflict", "merge commit: choose a mainline parent manually"
        rows.append(dict(sha=sha, subject=git("show", "-s", "--format=%s", sha),
                         status=status, reason=reason, files=paths))
    return rows


def batches(branch, base, rows):
    if branch == "main":
        week = datetime.date.today().strftime("%G-W%V")
        return [(f"main-{week}", rows)]
    version = branch.removeprefix("release-")
    tags = git("tag", "--list", f"upstream/v{version}.*", "--sort=version:refname").splitlines()
    remaining = list(rows)
    result = []
    for tag in tags:
        if command("git", "merge-base", "--is-ancestor", tag, base, check=False).returncode == 0:
            continue
        reachable = set(git("rev-list", tag).splitlines())
        group = [r for r in remaining if r["sha"] in reachable]
        if group:
            result.append((tag.removeprefix("upstream/"), group))
            remaining = [r for r in remaining if r not in group]
    if remaining:
        result.append((f"{branch}-{remaining[-1]['sha'][:12]}", remaining))
    return result


def body_for(batch, rows):
    lines = [f"Follow Talos Linux upstream {batch}.", "",
             "Part of HeimdallOS/heimdall#105", "",
             "Review each commit below before merging. Conflicts are kept in a separate draft.",
             "The ledger records proposals, not successful validation.", ""]
    for row in rows:
        subject = row["subject"].replace("\n", " ")
        lines.append(f"- [{subject}]({UPSTREAM}/commit/{row['sha']}): **{row['status']}** — {row['reason']}")
    lines.extend(["", "Run the e2e-qemu check before merging code changes.",
                  "GITHUB_TOKEN proposals need an explicit workflow dispatch: token-created events do not start PR CI.",
                  "Documentation: https://heimdallos.github.io/docs/project/upstream-sync/"])
    return "\n".join(lines) + "\n"


def add_assisted_trailer(cwd):
    message = git("log", "-1", "--format=%B", cwd=cwd)
    message = re.sub(r"^Assisted-by:.*\n?", "", message, flags=re.MULTILINE)
    message = git("interpret-trailers", "--trailer", "Assisted-by: LLM", input=message, cwd=cwd)
    git("commit", "--amend", "-s", "-F", "-", input=message, cwd=cwd)


def pick(sha, cwd):
    result = command("git", "cherry-pick", "-x", "-s", sha, cwd=cwd, check=False)
    if result.returncode == 0:
        add_assisted_trailer(cwd)
        return None
    paths = git("diff", "--name-only", "--diff-filter=U", cwd=cwd).splitlines()
    git("cherry-pick", "--abort", cwd=cwd)
    return "Cherry-pick requires manual resolution: " + (", ".join(paths) or result.stderr[-1500:])


def api(repo, endpoint, payload=None):
    args = ["gh", "api", f"repos/{repo}/{endpoint}"]
    if payload is not None:
        args += ["--method", "POST", "--input", "-"]
    result = command(*args, input=json.dumps(payload) if payload is not None else None)
    return json.loads(result.stdout)


def publish(repo, branch, base, title, body, draft):
    existing = api(repo, f"pulls?state=all&head={repo.split('/')[0]}:{branch}")
    if existing:
        return existing[0]["html_url"]
    try:
        result = api(repo, "pulls", dict(title=title, body=body, head=branch, base=base, draft=draft))
        return result["html_url"]
    except subprocess.CalledProcessError as error:
        if "not permitted to create" not in error.stderr and "Resource not accessible" not in error.stderr:
            raise
    compare = f"https://github.com/{repo}/compare/{base}...{branch}?expand=1"
    marker = f"<!-- upstream-sync:{branch} -->"
    # Paginate rather than losing deduplication after the first hundred issues.
    page = 1
    while True:
        issues = api(repo, f"issues?state=all&per_page=100&page={page}")
        for issue in issues:
            if marker in (issue.get("body") or ""):
                return issue["html_url"]
        if len(issues) < 100:
            break
        page += 1
    notice = ("Actions could not create this PR. A maintainer can open the compare link. "
              "For direct PR creation, enable 'Allow GitHub Actions to create and approve pull requests' "
              "in repository/organization Actions settings. This tool does not change settings.")
    print(notice)
    summary = os.environ.get("GITHUB_STEP_SUMMARY")
    if summary:
        with open(summary, "a") as output:
            output.write(f"\n{notice}\n\n{compare}\n")
    return api(repo, "issues", dict(title=title, body=f"{marker}\n{notice}\n\n{compare}\n\n{body}"))["html_url"]


def propose(repo, base, batch, rows, lane, policy):
    selected = [dict(r) for r in rows if r["status"] == lane]
    branch = f"upstream-sync/{batch}-{lane}"
    existing = command("git", "show-ref", "--verify", f"refs/remotes/origin/{branch}", check=False)
    if existing.returncode == 0:
        record = json.loads(git("show", f"refs/remotes/origin/{branch}:{STATE}/{batch}-{lane}.json"))
        saved = {r["sha"]: r for r in record["commits"]}
        rows = [saved.get(r["sha"], r) for r in rows]
        return publish(repo, branch, base, f"chore(upstream): review {batch} ({lane})",
                       body_for(batch, rows), lane == "conflict")
    if not selected:
        return None
    with tempfile.TemporaryDirectory(prefix="heimdall-upstream-") as temp:
        git("worktree", "add", "--detach", temp, f"origin/{base}")
        try:
            for row in selected:
                # Mixed policy commits stay unapplied: importing their CI could
                # execute upstream infrastructure with our repository token.
                protected = any(fnmatch.fnmatchcase(p, rule["pattern"])
                                for p in row["files"] for rule in policy["paths"])
                if protected or "merge commit:" in row["reason"]:
                    row["status"] = "unresolved"
                    row["reason"] += "; not applied; resolve manually from the upstream link"
                    continue
                error = pick(row["sha"], temp)
                if error and lane == "clean":
                    row["status"], row["reason"] = "conflict", error
                    next(r for r in rows if r["sha"] == row["sha"]).update(row)
                elif error:
                    row["status"], row["reason"] = "unresolved", error
                else:
                    row["status"] = "applied"
            selected = [r for r in selected if r["status"] != "conflict"]
            if not selected:
                return None
            draft = lane == "conflict" or any(r["status"] == "unresolved" for r in selected)
            ledger = Path(temp, STATE, f"{batch}-{lane}.json")
            ledger.parent.mkdir(parents=True, exist_ok=True)
            ledger.write_text(json.dumps({"batch": batch, "commits": selected}, indent=2) + "\n")
            git("add", str(ledger), cwd=temp)
            git("commit", "-s", "-m", f"chore(upstream): record {batch} {lane} proposal\n\nAssisted-by: LLM", cwd=temp)
            git("push", "origin", f"HEAD:refs/heads/{branch}", cwd=temp)
        finally:
            git("worktree", "remove", "--force", temp)
    updated = {r["sha"]: r for r in selected}
    return publish(repo, branch, base, f"chore(upstream): review {batch} ({lane})",
                   body_for(batch, [updated.get(r["sha"], r) for r in rows]), draft)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--branch", choices=("main", "release-1.15"), default="main")
    parser.add_argument("--base", default="main")
    parser.add_argument("--repo", default="HeimdallOS/heimdall")
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--output", default="upstream-result.json")
    args = parser.parse_args()
    git("check-ref-format", "--branch", args.base)
    if git("status", "--porcelain", "--untracked-files=no"):
        parser.error("tracked files are modified; use a clean checkout")
    git("fetch", "origin", f"+refs/heads/{args.base}:refs/remotes/origin/{args.base}",
        "+refs/heads/upstream-sync/*:refs/remotes/origin/upstream-sync/*")
    git("fetch", "--no-tags", UPSTREAM + ".git",
        f"+refs/heads/{args.branch}:refs/remotes/upstream/{args.branch}",
        "+refs/tags/v1.15.*:refs/tags/upstream/v1.15.*")
    policy = read_json_yaml(Path(__file__).with_name("skip.yaml"))
    rows = inventory(f"origin/{args.base}", f"upstream/{args.branch}", policy)
    groups = batches(args.branch, f"origin/{args.base}", rows)
    urls = []
    if not args.dry_run:
        for batch, group in groups:
            for lane in ("clean", "conflict"):
                url = propose(args.repo, args.base, batch, group, lane, policy)
                if url:
                    print(url)
                    urls.append(url)
    report = dict(branch=args.branch, dry_run=args.dry_run, commits=rows, proposals=urls)
    Path(args.output).write_text(json.dumps(report, indent=2) + "\n")
    counts = {status: sum(r["status"] == status for r in rows) for status in sorted({r["status"] for r in rows})}
    print(json.dumps(dict(branch=args.branch, counts=counts, proposals=urls), sort_keys=True))


if __name__ == "__main__":
    main()
