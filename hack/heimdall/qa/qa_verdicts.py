#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Collects QA verdicts from the comments of an issue or a pull request.

A verdict is a comment with a line such as

    ### QA Result: PASS

followed by the evidence: what was tested, on which build, and links to the
recording and the logs. PASS, FAIL and BLOCKED are accepted. The latest
verdict wins. The script sets one of the labels "qa: pass", "qa: fail" or
"qa: blocked", writes a table of all verdicts to the job summary and, for a
pull request, publishes it as the "QA verdicts" check on the head commit.

The check is informational: it passes when the latest verdict is PASS and
is neutral otherwise, so that it never blocks a merge.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys

VERDICT = re.compile(r"^\s*###\s*QA Result:\s*(PASS|FAIL|BLOCKED)\b", re.IGNORECASE | re.MULTILINE)
LABELS = {"PASS": ("qa: pass", "0e8a16"), "FAIL": ("qa: fail", "d93f0b"), "BLOCKED": ("qa: blocked", "fbca04")}
CHECK_NAME = "QA verdicts"


def verdicts(comments: list[dict]) -> list[dict]:
    """Returns the verdicts found in issue comments from the REST API, oldest first."""
    found = []
    for comment in comments:
        match = VERDICT.search(comment.get("body") or "")
        if match:
            found.append({
                "verdict": match.group(1).upper(),
                "author": comment["user"]["login"],
                "created": comment["created_at"],
                "url": comment["html_url"],
            })

    return sorted(found, key=lambda v: v["created"])


def summary(found: list[dict]) -> tuple[str, str, str]:
    """Returns the check conclusion, its title and a Markdown report."""
    if not found:
        return "neutral", "No QA verdict yet", (
            "Nobody has posted a QA verdict. A tester posts a comment that starts with "
            "`### QA Result: PASS`, `FAIL` or `BLOCKED`, followed by the evidence."
        )

    latest = found[-1]
    rows = [f"| {v['verdict']} | @{v['author']} | {v['created']} | [comment]({v['url']}) |" for v in found]
    report = "\n".join([
        f"The latest verdict is **{latest['verdict']}** from @{latest['author']}.",
        "",
        "| Verdict | Tester | Posted | Evidence |",
        "|---|---|---|---|",
        *rows,
    ])
    conclusion = "success" if latest["verdict"] == "PASS" else "neutral"
    return conclusion, f"QA: {latest['verdict']}", report


def gh(*args: str, stdin: str | None = None) -> str:
    return subprocess.run(["gh", *args], check=True, capture_output=True, text=True, input=stdin).stdout


def main() -> int:
    parser = argparse.ArgumentParser(description="Collect QA verdicts into labels and a check.")
    parser.add_argument("number", type=int, help="issue or pull request number")
    parser.add_argument("--repo", default=os.environ.get("GITHUB_REPOSITORY", "HeimdallOS/heimdall"))
    args = parser.parse_args()

    item = json.loads(gh("api", f"repos/{args.repo}/issues/{args.number}"))
    pages = gh("api", "--paginate", "--slurp", f"repos/{args.repo}/issues/{args.number}/comments")
    comments = [c for page in json.loads(pages) for c in page]
    found = verdicts(comments)
    conclusion, title, report = summary(found)
    print(f"{title}\n\n{report}")

    existing = {label["name"] for label in item["labels"]}
    wanted = LABELS[found[-1]["verdict"]][0] if found else None
    for name, color in LABELS.values():
        if name == wanted and name not in existing:
            gh("label", "create", name, "-R", args.repo, "--color", color, "--force",
               "--description", "Latest QA verdict, collected by the qa-verdicts workflow")
            gh("issue", "edit", str(args.number), "-R", args.repo, "--add-label", name)
        elif name != wanted and name in existing:
            gh("issue", "edit", str(args.number), "-R", args.repo, "--remove-label", name)

    if "pull_request" in item:
        head = json.loads(gh("api", f"repos/{args.repo}/pulls/{args.number}"))["head"]["sha"]
        payload = {
            "name": CHECK_NAME,
            "head_sha": head,
            "status": "completed",
            "conclusion": conclusion,
            "output": {"title": title, "summary": report},
        }
        gh("api", f"repos/{args.repo}/check-runs", "--method", "POST", "--input", "-", stdin=json.dumps(payload))

    step_summary = os.environ.get("GITHUB_STEP_SUMMARY")
    if step_summary:
        with open(step_summary, "a", encoding="utf-8") as out:
            out.write(f"## {title}\n\n{report}\n")

    return 0


if __name__ == "__main__":
    sys.exit(main())
