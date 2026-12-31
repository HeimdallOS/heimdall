#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Finds the newest commit on main that is good enough for an edge release.

A commit qualifies when two things hold for the commit itself or for the
head commit of the pull request that brought it to main:

  * every check has finished and none of them failed, informational checks
    aside (the pull request title, the QA verdicts and the weekly full
    run of the integration tests);
  * the e2e-qemu job, which boots a QEMU cluster and runs the integration
    tests, succeeded.

The script prints the commit to standard output, or nothing when no recent
commit qualifies, and explains every rejected commit on standard error.
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys

E2E_CHECK = "e2e-qemu"
# Checks that never decide whether a commit is releasable.
INFORMATIONAL = {"conventional-commit", "QA verdicts", "collect", "edge-release", "triage", "e2e-full / e2e-qemu"}
BAD = {"failure", "cancelled", "timed_out", "action_required", "startup_failure", "stale"}


def verdict(check_runs: list[dict]) -> tuple[bool, str]:
    """Decides from the check runs of a commit (and its pull request head)
    whether the commit is releasable, and says why not."""
    relevant = [c for c in check_runs if c["name"] not in INFORMATIONAL]

    running = sorted({c["name"] for c in relevant if c["status"] != "completed"})
    if running:
        return False, "checks still running: " + ", ".join(running)

    failed = sorted({c["name"] for c in relevant if c["conclusion"] in BAD})
    if failed:
        return False, "checks failed: " + ", ".join(failed)

    if not any(c["name"] == E2E_CHECK and c["conclusion"] == "success" for c in relevant):
        return False, f"no successful {E2E_CHECK} run"

    return True, "all checks and the e2e run passed"


def gh_api(path: str):
    out = subprocess.run(["gh", "api", path], check=True, capture_output=True, text=True).stdout
    return json.loads(out)


def check_runs(repo: str, sha: str) -> list[dict]:
    return gh_api(f"repos/{repo}/commits/{sha}/check-runs?per_page=100")["check_runs"]


def main() -> int:
    parser = argparse.ArgumentParser(description="Pick the commit for the weekly edge release.")
    parser.add_argument("--repo", default=os.environ.get("GITHUB_REPOSITORY", "HeimdallOS/heimdall"))
    parser.add_argument("--branch", default="main")
    parser.add_argument("--depth", type=int, default=50, help="how many recent commits to consider")
    args = parser.parse_args()

    commits = gh_api(f"repos/{args.repo}/commits?sha={args.branch}&per_page={args.depth}")
    for commit in commits:
        sha = commit["sha"]
        runs = check_runs(args.repo, sha)
        for pr in gh_api(f"repos/{args.repo}/commits/{sha}/pulls"):
            if pr.get("merged_at"):
                runs += check_runs(args.repo, pr["head"]["sha"])

        ok, reason = verdict(runs)
        title = commit["commit"]["message"].splitlines()[0]
        print(f"{sha[:12]} {title}: {reason}", file=sys.stderr)
        if ok:
            print(sha)
            return 0

    return 0


if __name__ == "__main__":
    sys.exit(main())
