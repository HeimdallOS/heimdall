#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Select deterministic lines or the newest line's weekly/candidate round."""
import json
import os
from pathlib import Path
import re
import subprocess

from lines import LINES


def select(event_name, event, releases, repository):
    newest = max((line for line in LINES if not line.get("upstream")),
                 key=lambda line: tuple(map(int, line["name"].lstrip("v").split("."))))["name"]
    inputs = event.get("inputs") or {}
    tag = inputs.get("release_tag", "")
    agent = inputs.get("round") in ("weekly", "rc") or event.get("schedule") == "17 3 * * 0"
    if event_name == "workflow_run":
        run = event["workflow_run"]
        if run["conclusion"] != "success" or (run.get("head_repository") or {}).get("full_name") != repository:
            return [], False, ""
        candidates = [release for release in releases
                      if release["prerelease"] and not release["draft"]
                      and release["tag_name"].startswith(newest + ".")
                      and run["run_started_at"] <= release["published_at"] <= run["updated_at"]]
        if not candidates:
            return [], False, ""
        tag = max(candidates, key=lambda release: release["published_at"])["tag_name"]
        agent = True
    elif event_name == "release":
        release = event["release"]
        if not release["prerelease"] or release["draft"] or not release["tag_name"].startswith(newest + "."):
            return [], False, ""
        tag, agent = release["tag_name"], True
    if tag:
        if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+-[A-Za-z0-9.-]+", tag) or not tag.startswith(newest + "."):
            raise ValueError("release_tag must name a prerelease of the newest HeimdallOS line")
        if inputs.get("round") != "rc" and event_name == "workflow_dispatch":
            raise ValueError("release_tag requires round=rc")
    if agent:
        return [newest], True, tag
    wanted = inputs.get("lines", "").split()
    known = {line["name"] for line in LINES}
    if set(wanted) - known:
        raise ValueError("unknown release line")
    return wanted or [line["name"] for line in LINES], False, ""


def main():
    event_name = os.environ["GITHUB_EVENT_NAME"]
    event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text())
    repo = os.environ["GITHUB_REPOSITORY"]
    releases = []
    if event_name == "workflow_run" and event["workflow_run"]["conclusion"] == "success":
        releases = json.loads(subprocess.check_output(["gh", "api", f"repos/{repo}/releases?per_page=100"], text=True))
    matrix, agent, tag = select(event_name, event, releases, repo)
    if tag and event_name == "workflow_run":
        runs = json.loads(subprocess.check_output([
            "gh", "api", f"repos/{repo}/actions/workflows/heimdall-redteam.yaml/runs?per_page=100"], text=True))["workflow_runs"]
        if any(run["display_title"] == f"redteam {tag}"
               and (run["status"] != "completed" or run["conclusion"] == "success") for run in runs):
            print("::notice::The published-release event already scheduled this candidate.")
            matrix, agent, tag = [], False, ""
    if tag and event_name == "workflow_dispatch":
        release = json.loads(subprocess.check_output(["gh", "api", f"repos/{repo}/releases/tags/{tag}"], text=True))
        if release["draft"] or not release["prerelease"]:
            raise SystemExit("release_tag must already be published as a prerelease")
    with open(os.environ["GITHUB_OUTPUT"], "a") as out:
        out.write(f"matrix={json.dumps(matrix)}\nagent={str(agent).lower()}\ntag={tag}\n")
    print(f"Release lines: {matrix}; agent eligible: {agent}; candidate: {tag or 'configured image'}")


if __name__ == "__main__":
    main()
