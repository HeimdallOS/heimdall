#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Daily housekeeping for the HeimdallOS issue tracker.

The bot follows simple, predictable rules and uses nothing but the gh CLI:

  * a new issue without an area label gets one to three area labels, chosen
    by keywords in its title and body;
  * a new bug report that has no version, configuration or logs gets one
    comment that asks for the missing pieces and the needs-info label;
  * a new issue whose title is close to the title of another issue gets one
    comment that links the likely duplicates;
  * an open pull request without activity for a month gets the stale label
    and one comment; the label goes away when the author pushes or replies.

Every comment carries a hidden marker, so the bot never posts the same kind
of comment twice, and a footer that says a bot wrote it. Nothing is closed.
"""

from __future__ import annotations

import argparse
import dataclasses
import datetime as dt
import difflib
import json
import os
import pathlib
import re
import subprocess
import sys
from typing import Iterable

BOT_LOGIN = "github-actions"

# Area labels and the words that select them. A pattern is a regular
# expression matched case-insensitively against the title and the body.
AREAS: dict[str, tuple[str, list[str]]] = {
    "area/network": (
        "Links, addresses, routes, DNS, VIPs and CNI",
        [r"network", r"interface", r"bond", r"vlan", r"bridge", r"dns", r"dhcp", r"route",
         r"wireguard", r"\bcni\b", r"cilium", r"flannel", r"\bmtu\b", r"\bvip\b", r"nftables"],
    ),
    "area/discovery": (
        "Cluster discovery and KubeSpan",
        [r"kubespan", r"discovery", r"\bmembers?\b", r"affiliate"],
    ),
    "area/storage": (
        "Disks, partitions, volumes and mounts",
        [r"\bdisks?\b", r"volume", r"partition", r"\braid\b", r"\bmount", r"\bnfs\b", r"\brbd\b",
         r"\bceph\b", r"longhorn", r"\bephemeral\b", r"\bluks\b", r"\bcsi\b", r"\biscsi\b"],
    ),
    "area/etcd": ("etcd membership, backup and recovery", [r"\betcd\b"]),
    "area/kubernetes": (
        "Kubelet and control plane components",
        [r"kubelet", r"apiserver", r"scheduler", r"controller-manager", r"\bkubernetes\b",
         r"\bk8s\b", r"static pod", r"kube-proxy", r"coredns"],
    ),
    "area/install-upgrade": (
        "Installation, boot, upgrade and rollback",
        [r"\binstall", r"upgrade", r"rollback", r"\biso\b", r"\bboot", r"grub", r"\buefi\b",
         r"secure ?boot", r"\bpxe\b", r"imager"],
    ),
    "area/config": (
        "Machine configuration documents and patches",
        [r"machine ?config", r"config patch", r"apply-config", r"gen config", r"config document",
         r"\bv1alpha1\b"],
    ),
    "area/cli": ("talosctl and other command-line tools", [r"talosctl", r"\bcli\b", r"command line"]),
    "area/extensions": (
        "System extensions, drivers and kernel modules",
        [r"extension", r"nvidia", r"\bgpu\b", r"\bdrivers?\b", r"kernel module", r"firmware"],
    ),
    "area/security": (
        "Vulnerabilities, certificates and access control",
        [r"\bcve-", r"vulnerab", r"certificate", r"\btls\b", r"\bpki\b", r"\brbac\b", r"selinux"],
    ),
    "area/docs": ("Documentation and the website", [r"\bdocs?\b", r"documentation", r"readme", r"typo"]),
    "area/ci": ("CI, release workflows and runners", [r"\bci\b", r"workflow", r"github actions", r"runner", r"\be2e\b"]),
}
MAX_AREAS = 3

PROCESS_LABELS: dict[str, tuple[str, str]] = {
    "needs-info": ("d876e3", "The report lacks information that a maintainer needs to investigate"),
    "possible-duplicate": ("cfd3d7", "The bot found issues with a similar title"),
    "stale": ("ededed", "No activity for a month"),
    "needs qa": ("1d76db", "Ready for a tester; puts the pull request on the QA board"),
}

MARK_MISSING_INFO = "<!-- heimdall-bot:missing-info -->"
MARK_DUPLICATES = "<!-- heimdall-bot:duplicates -->"
MARK_STALE = "<!-- heimdall-bot:stale -->"

STOPWORDS = {
    "a", "an", "the", "and", "or", "of", "on", "in", "to", "for", "with", "is", "are", "be", "not",
    "does", "do", "when", "after", "from", "at", "by", "it", "as", "can", "cannot", "no", "bug",
    "feature", "request", "fails", "failed", "error", "issue",
}

HTML_COMMENT = re.compile(r"<!--.*?-->", re.DOTALL)
CODE_BLOCK = re.compile(r"```[^\n]*\n(.*?)```", re.DOTALL)
VERSION = re.compile(r"\bv?\d+\.\d+\.\d+\b")
CONFIG_LINE = re.compile(r"^\s*(machine|cluster|version|apiVersion|kind)\s*:", re.MULTILINE)
ATTACHMENT = re.compile(
    r"https://github\.com/(user-attachments/files|[^/\s]+/[^/\s]+/files)/|\.(log|txt|tar\.gz|tgz|zip)\b",
    re.IGNORECASE,
)


TEMPLATE_DIR = pathlib.Path(__file__).resolve().parents[3] / ".github" / "ISSUE_TEMPLATE"


def template_lines(directory: pathlib.Path = TEMPLATE_DIR) -> set[str]:
    """Collects the non-empty lines of the issue templates."""
    lines = set()
    for template in directory.glob("*.md"):
        lines |= {line.strip() for line in template.read_text(encoding="utf-8").splitlines() if line.strip()}
    return lines


# --- Rules. Pure functions, covered by test_heimdall_bot.py. ---


def reporter_text(body: str, template: set[str]) -> str:
    """Drops HTML comments and the lines copied from an issue template, so that
    only what the reporter wrote is left. The template mentions talosctl,
    Kubernetes and boot failures, which would otherwise select areas and
    count as information in every report."""
    text = HTML_COMMENT.sub("", body)
    # Code fences stay, or the reporter's own code blocks would lose their edges.
    return "\n".join(
        line for line in text.splitlines() if line.strip().startswith("```") or line.strip() not in template
    )


def areas_for(text: str) -> list[str]:
    """Returns up to MAX_AREAS area labels, the best keyword matches first."""
    scores = {}
    for label, (_, patterns) in AREAS.items():
        hits = sum(len(re.findall(p, text, re.IGNORECASE)) for p in patterns)
        if hits:
            scores[label] = hits

    return sorted(scores, key=lambda label: (-scores[label], label))[:MAX_AREAS]


def is_bug_report(labels: Iterable[str], body: str) -> bool:
    return "bug" in labels or "## Bug Report" in body


def missing_bug_info(body: str) -> list[str]:
    """Lists what a bug report lacks: the version, the configuration, the logs.

    Pass the body through reporter_text first: template text and HTML
    comments do not count, because a reporter who leaves the template
    untouched has not told us anything yet.
    """
    text = body
    blocks = CODE_BLOCK.findall(text)
    config_blocks = [b for b in blocks if CONFIG_LINE.search(b)]
    log_blocks = [b for b in blocks if b not in config_blocks and len(b.strip().splitlines()) >= 3]

    missing = []
    if not VERSION.search(text):
        missing.append("version")
    if not config_blocks and not CONFIG_LINE.search(text):
        missing.append("config")
    if not log_blocks and not ATTACHMENT.search(text):
        missing.append("logs")

    return missing


def title_tokens(title: str) -> set[str]:
    words = re.findall(r"[a-z0-9][a-z0-9._-]*", title.lower())
    return {w for w in words if w not in STOPWORDS and len(w) > 1}


def titles_similar(a: str, b: str) -> bool:
    """Two titles are similar when most of their meaningful words are shared,
    or when the titles differ only in a few characters."""
    ta, tb = title_tokens(a), title_tokens(b)
    if not ta or not tb:
        return False

    shared = ta & tb
    jaccard = len(shared) / len(ta | tb)
    if len(shared) >= 2 and jaccard >= 0.6:
        return True

    ratio = difflib.SequenceMatcher(None, " ".join(sorted(ta)), " ".join(sorted(tb))).ratio()
    return ratio >= 0.85


def footer(run_url: str) -> str:
    return (
        "\n\n---\n"
        f"<sub>Posted by the HeimdallOS bot ([heimdall-bot workflow]({run_url})), which follows simple keyword rules "
        "and is not a person. If it got something wrong, reply here and a maintainer will correct it.</sub>"
    )


def missing_info_comment(missing: list[str], run_url: str) -> str:
    asks = {
        "version": "- the HeimdallOS version of the client and the nodes, from `talosctl version --nodes <node-IP>`;",
        "config": "- the machine configuration or the patch that matters for the failure, with secrets removed;",
        "logs": "- logs from the failure: a support bundle from `talosctl support --nodes <node-IP>`, "
        "or the console and `talosctl logs` output, attached as a file or in a code block.",
    }
    lines = [
        MARK_MISSING_INFO,
        "Thank you for the report. To investigate it, a maintainer needs a few more details:",
        "",
        *[asks[m] for m in missing],
        "",
        "Please add them to the issue description or in a reply.",
    ]
    return "\n".join(lines) + footer(run_url)


def duplicates_comment(candidates: list[dict], run_url: str) -> str:
    lines = [
        MARK_DUPLICATES,
        "These issues have a similar title and may describe the same problem:",
        "",
        *[f"- #{c['number']} {c['title']} ({c['state'].lower()})" for c in candidates],
        "",
        "If one of them is the same problem, a maintainer will close this issue as a duplicate. "
        "If it is a different problem, say how it differs and the label will be removed.",
    ]
    return "\n".join(lines) + footer(run_url)


def stale_comment(days: int, run_url: str) -> str:
    return (
        f"{MARK_STALE}\nThis pull request has had no activity for {days} days. "
        "Is it still in progress? Push a change or reply, and the stale label will be removed. "
        "The bot never closes pull requests."
    ) + footer(run_url)


# --- GitHub access through the gh CLI. ---


@dataclasses.dataclass
class GitHub:
    repo: str
    dry_run: bool
    actions: list[str] = dataclasses.field(default_factory=list)

    def _gh(self, *args: str) -> str:
        result = subprocess.run(["gh", *args], check=True, capture_output=True, text=True)
        return result.stdout

    def json(self, *args: str):
        return json.loads(self._gh(*args) or "null")

    def write(self, description: str, *args: str) -> None:
        """Runs a gh command that changes something, or only records it in a dry run."""
        self.actions.append(description)
        print(("would: " if self.dry_run else "") + description)
        if not self.dry_run:
            self._gh(*args)

    def ensure_labels(self) -> None:
        existing = {label["name"] for label in self.json("label", "list", "-R", self.repo, "--limit", "500", "--json", "name")}
        wanted = {name: ("0e8a16", desc) for name, (desc, _) in AREAS.items()} | PROCESS_LABELS
        for name, (color, desc) in wanted.items():
            if name not in existing:
                self.write(f"create label {name}", "label", "create", name, "-R", self.repo, "--color", color, "--description", desc)

    def comments(self, kind: str, number: int) -> list[dict]:
        return self.json(kind, "view", str(number), "-R", self.repo, "--json", "comments")["comments"]


def has_marker(comments: list[dict], marker: str) -> bool:
    return any(marker in c.get("body", "") for c in comments)


def parse_time(value: str) -> dt.datetime:
    return dt.datetime.fromisoformat(value.replace("Z", "+00:00"))


# --- The daily run. ---


def triage_new_issues(gh: GitHub, since: dt.datetime, run_url: str) -> None:
    template = template_lines()
    issues = gh.json("issue", "list", "-R", gh.repo, "--state", "all", "--limit", "1000",
                     "--json", "number,title,body,state,labels,createdAt")
    new = [i for i in issues if i["state"] == "OPEN" and parse_time(i["createdAt"]) >= since]

    for issue in new:
        number, labels = issue["number"], {label["name"] for label in issue["labels"]}
        body = issue.get("body") or ""
        own_text = reporter_text(body, template)
        comments = None

        if not any(label.startswith("area/") for label in labels):
            areas = areas_for(issue["title"] + "\n" + own_text)
            if areas:
                gh.write(f"#{number}: add {', '.join(areas)}", "issue", "edit", str(number), "-R", gh.repo, "--add-label", ",".join(areas))

        if is_bug_report(labels, body):
            missing = missing_bug_info(own_text)
            comments = gh.comments("issue", number)
            if missing and not has_marker(comments, MARK_MISSING_INFO):
                gh.write(f"#{number}: ask for {', '.join(missing)}", "issue", "comment", str(number), "-R", gh.repo,
                         "--body", missing_info_comment(missing, run_url))
                gh.write(f"#{number}: add needs-info", "issue", "edit", str(number), "-R", gh.repo, "--add-label", "needs-info")

        others = [o for o in issues if o["number"] != number and o["number"] < number]
        candidates = [o for o in others if titles_similar(issue["title"], o["title"])][:5]
        if candidates:
            comments = comments if comments is not None else gh.comments("issue", number)
            if not has_marker(comments, MARK_DUPLICATES):
                gh.write(f"#{number}: possible duplicate of {', '.join('#%d' % c['number'] for c in candidates)}",
                         "issue", "comment", str(number), "-R", gh.repo, "--body", duplicates_comment(candidates, run_url))
                gh.write(f"#{number}: add possible-duplicate", "issue", "edit", str(number), "-R", gh.repo,
                         "--add-label", "possible-duplicate")


def flag_stale_pull_requests(gh: GitHub, now: dt.datetime, stale_days: int, run_url: str) -> None:
    pulls = gh.json("pr", "list", "-R", gh.repo, "--state", "open", "--limit", "200",
                    "--json", "number,updatedAt,labels,isDraft")

    for pr in pulls:
        number, labels = pr["number"], {label["name"] for label in pr["labels"]}
        details = gh.json("pr", "view", str(number), "-R", gh.repo, "--json", "comments,commits")
        comments = details["comments"]

        if "stale" in labels:
            # Remove the label once a person pushed or replied after the bot's comment.
            marks = [parse_time(c["createdAt"]) for c in comments if MARK_STALE in c.get("body", "")]
            if not marks:
                continue
            flagged = max(marks)
            replied = any(parse_time(c["createdAt"]) > flagged and c["author"]["login"] != BOT_LOGIN for c in comments)
            pushed = any(parse_time(c["committedDate"]) > flagged for c in details["commits"])
            if replied or pushed:
                gh.write(f"PR #{number}: remove stale, there was activity", "pr", "edit", str(number), "-R", gh.repo,
                         "--remove-label", "stale")
            continue

        idle = now - parse_time(pr["updatedAt"])
        if idle.days >= stale_days and not has_marker(comments, MARK_STALE):
            gh.write(f"PR #{number}: no activity for {idle.days} days", "pr", "comment", str(number), "-R", gh.repo,
                     "--body", stale_comment(idle.days, run_url))
            gh.write(f"PR #{number}: add stale", "pr", "edit", str(number), "-R", gh.repo, "--add-label", "stale")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--repo", default=os.environ.get("GITHUB_REPOSITORY", "HeimdallOS/heimdall"))
    parser.add_argument("--days", type=int, default=2, help="look at issues opened in the last DAYS days")
    parser.add_argument("--stale-days", type=int, default=30, help="flag pull requests idle for this many days")
    parser.add_argument("--dry-run", action="store_true", help="print the actions instead of taking them")
    args = parser.parse_args()

    now = dt.datetime.now(dt.timezone.utc)
    server = os.environ.get("GITHUB_SERVER_URL", "https://github.com")
    run_id = os.environ.get("GITHUB_RUN_ID")
    run_url = f"{server}/{args.repo}/actions/runs/{run_id}" if run_id else f"{server}/{args.repo}/actions/workflows/heimdall-bot.yaml"

    gh = GitHub(repo=args.repo, dry_run=args.dry_run)
    gh.ensure_labels()
    triage_new_issues(gh, now - dt.timedelta(days=args.days), run_url)
    flag_stale_pull_requests(gh, now, args.stale_days, run_url)

    summary = os.environ.get("GITHUB_STEP_SUMMARY")
    if summary:
        with open(summary, "a", encoding="utf-8") as out:
            mode = " (dry run, nothing was changed)" if args.dry_run else ""
            out.write(f"## heimdall-bot{mode}\n\n")
            out.write("\n".join(f"- {a}" for a in gh.actions) if gh.actions else "Nothing to do.")
            out.write("\n")

    return 0


if __name__ == "__main__":
    sys.exit(main())
