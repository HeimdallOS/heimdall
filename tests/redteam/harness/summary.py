# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.

"""Turns the private results of attack rounds into what may be published.

The public summary holds counts only: how many attempts were made, which
ATT&CK techniques they used, how many findings each severity has. It never
names the check, the surface or the evidence of an open finding. The report
command writes a test report in the format of heimdallos.github.io/reports
(schema version 1) from the summaries of all lines.

Usage:
  python3 -m harness.summary line --results DIR --line v1.15 > summary.json
  python3 -m harness.summary report --summaries DIR --commit SHA \
      --run URL --version main --fixed "GHSA-...: title" > report.json
"""

import argparse
import collections
import datetime
import json
import pathlib

from harness.common import SEVERITIES


def line_summary(results_dir: str, line: str, stand_path: str = "") -> dict:
    base = pathlib.Path(results_dir)
    results = []
    for path in sorted(base.glob("results*.json")):
        results += json.loads(path.read_text())
    agent = base / "agent" / "attempts.jsonl"
    agent_attempts = []
    if agent.exists():
        for record in agent.read_text().splitlines():
            try:
                agent_attempts.append(json.loads(record))
            except ValueError:
                continue
    findings = [json.loads(p.read_text()) for p in sorted(base.glob("**/findings/*.json"))]
    outcomes = collections.Counter(r["outcome"] for r in results)
    techniques = sorted({r["technique"] for r in results if r.get("technique")} |
                        {a.get("technique") for a in agent_attempts if a.get("technique")})
    severities = collections.Counter(f.get("severity", "medium") for f in findings)
    stand = json.loads(pathlib.Path(stand_path).read_text()) if stand_path else {}
    exit_status = base / "agent" / "exit-status"
    return {
        "line": line,
        "images": {key: stand.get(key) for key in ("imager", "installer")},
        "attempts": len(results) + len(agent_attempts),
        "deterministic": {k: outcomes.get(k, 0) for k in ("pass", "fail", "error", "info")},
        "agent_attempts": len(agent_attempts),
        "agent_ran": (base / "agent" / "ran").exists(),
        "agent_exit_status": int(exit_status.read_text()) if exit_status.exists() else None,
        "techniques": techniques,
        "findings": {s: severities.get(s, 0) for s in SEVERITIES},
    }


def report(summaries_dir: str, commit: str, runs: list, version: str, fixed: list) -> dict:
    summaries = [json.loads(p.read_text()) for p in sorted(pathlib.Path(summaries_dir).glob("*/summary.json"))]
    date = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    suites = []
    for s in summaries:
        open_findings = sum(s["findings"].values())
        det = s["deterministic"]
        images = ", ".join(f"{key}={value}" for key, value in s.get("images", {}).items() if value) or "not recorded"
        by_severity = ", ".join(f"{n} {sev}" for sev, n in s["findings"].items() if n) or "none"
        suites.append({
            "name": f"security stand / {s['line']} / deterministic attacks",
            "status": "passed" if det["fail"] + det["error"] == 0 else "failed",
            "passed": det["pass"],
            "failed": det["fail"] + det["error"],
            "skipped": 0,
            "unit": "attack attempts",
            "link": runs[0] if runs else None,
            "notes": (f"Images: {images}. {det['info']} informational checks. {s['attempts']} attempts with {len(s['techniques'])} ATT&CK techniques "
                      f"({', '.join(s['techniques'])}). Open findings by severity: {by_severity}. "
                      "Details of open findings are published with the release that fixes them."),
        })
        agent_status = "not-run"
        if s["agent_ran"]:
            agent_status = {0: "passed", 124: "skipped"}.get(s.get("agent_exit_status"), "failed")
        suites.append({
            "name": f"security stand / {s['line']} / attacker agent",
            "status": agent_status,
            "passed": None,
            "failed": None,
            "skipped": None,
            "unit": "",
            "link": runs[0] if runs else None,
            "notes": (f"{s['agent_attempts']} recorded attempts. Agent exit status: {s.get('agent_exit_status')}; 124 means the time budget ended. "
                      "Counts may be partial; findings are in the open findings above."
                      if s["agent_ran"] else "The attacker agent did not run in this round."),
        })
    notes = "Security stand round. Counts only; a finding is described here after its fix is released."
    if fixed:
        notes += " Fixed and disclosed: " + "; ".join(fixed) + "."
    return {
        "schema": 1,
        "id": f"{date[:10]}-security-stand-{commit[:7]}",
        "title": "Security stand",
        "version": version,
        "repository": "HeimdallOS/heimdall",
        "commit": commit,
        "date": date,
        "runs": runs,
        "notes": notes,
        "suites": suites,
        "scenarios": [],
        "coverage": {"percent": None, "link": None},
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    sub = parser.add_subparsers(dest="command", required=True)
    one = sub.add_parser("line")
    one.add_argument("--results", required=True)
    one.add_argument("--line", required=True)
    one.add_argument("--stand", default="")
    rep = sub.add_parser("report")
    rep.add_argument("--summaries", required=True)
    rep.add_argument("--commit", required=True)
    rep.add_argument("--run", action="append", default=[])
    rep.add_argument("--version", default="main")
    rep.add_argument("--fixed", action="append", default=[])
    args = parser.parse_args()
    if args.command == "line":
        data = line_summary(args.results, args.line, args.stand)
    else:
        data = report(args.summaries, args.commit, args.run, args.version, args.fixed)
    print(json.dumps(data, indent=2))


if __name__ == "__main__":
    main()
