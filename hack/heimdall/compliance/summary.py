#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Summarise the results of a compliance run.

Reads what sonobuoy.sh, kube-bench.sh and kubescape.sh saved in a results
directory, writes summary.json there and prints a Markdown summary for the
job page. summary.json is what the website's report importer reads; its
format is described in reports/README.md of HeimdallOS/heimdallos.github.io.

The exit code is 1 when the conformance tests did not pass or when a tool
left no results. Benchmark findings do not change the exit code: every
cluster has some, and the report shows their number.

    hack/heimdall/compliance/summary.py <results-dir> > summary.md
"""

import json
import pathlib
import re
import sys
import xml.etree.ElementTree as ET

FORMAT = "heimdall-compliance/1"

KUBESCAPE_NAMES = {
    "nsa": "Kubescape: NSA-CISA Kubernetes Hardening Guidance",
    "mitre": "Kubescape: MITRE ATT&CK",
}


def read_json(path):
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None


def missing(name, unit, why):
    return {"name": name, "status": "failed", "passed": None, "failed": None, "skipped": None,
            "unit": unit, "score": None, "notes": why}


def hydrophone(directory):
    name = "Kubernetes conformance (Hydrophone)"
    try:
        root = ET.parse(directory / "junit_01.xml").getroot()
    except (OSError, ET.ParseError):
        return missing(name, "tests", "Hydrophone left no valid JUnit results.")
    diagnostics = []
    if not (directory / "exit-code").is_file() or (directory / "exit-code").read_text().strip() != "0":
        diagnostics.append("Hydrophone did not finish successfully.")
    if not (directory / "e2e.log").is_file() or not (directory / "e2e.log").stat().st_size:
        diagnostics.append("Hydrophone left no e2e log.")
    cases = list(root.iter("testcase"))
    selected = [case for case in cases if "[Conformance]" in case.get("name", "")]
    if not selected:
        return missing(name, "tests", "No conformance test cases were recorded.")
    failed = sum(case.find("failure") is not None or case.find("error") is not None for case in selected)
    skipped = sum(case.find("skipped") is not None for case in selected)
    passed = len(selected) - failed - skipped
    return {"name": name, "status": "passed" if failed == 0 and skipped == 0 and not diagnostics else "failed",
            "passed": passed, "failed": failed, "skipped": skipped, "unit": "tests", "score": None,
            "notes": "Full [Conformance] selection without exclusions; a skipped selected test fails the gate. " + " ".join(diagnostics)}


def conformance(directory):
    mode = (directory / "mode").read_text().strip() if (directory / "mode").exists() else "full"
    name = f"Kubernetes conformance (Sonobuoy, {mode} mode)"
    text = (directory / "results.txt").read_text() if (directory / "results.txt").exists() else ""
    counts = {key.lower(): int(value) for key, value in re.findall(r"^(Passed|Failed|Skipped|Total):\s*(\d+)", text, re.M)}
    plugin_status = re.search(r"^Status:\s*(\S+)", text, re.M)
    if not counts or not plugin_status:
        return missing(name, "tests", "Sonobuoy left no results; the job log shows why.")

    failed_tests = []
    detailed = directory / "detailed.jsonl"
    if detailed.exists():
        for line in detailed.read_text().splitlines():
            try:
                item = json.loads(line)
            except ValueError:
                continue
            if item.get("status") == "failed":
                failed_tests.append(item.get("name", "?"))

    passed = plugin_status.group(1) == "passed" and counts.get("failed", 0) == 0 and counts.get("passed", 0) > 0
    notes = (f"Sonobuoy reports {counts.get('passed', 0)} passed cases for {mode} mode. "
             "Skipped tests are the ones outside the conformance suite.")
    if mode == "quick":
        notes = "Quick mode runs a single e2e test to check that the harness can run; it is not a full conformance result."
    else:
        raw = directory / "plugin/plugins/e2e/results/global"
        try:
            cases = [case for path in raw.glob("junit*.xml") for case in ET.parse(path).getroot().iter("testcase")
                     if "[Conformance]" in case.get("name", "")]
        except (OSError, ET.ParseError):
            cases = []
        if not cases or not (raw / "e2e.log").is_file() or not (raw / "e2e.log").stat().st_size:
            passed = False
            notes += " Full-run JUnit or e2e log evidence is missing or invalid."
        elif any(case.find("skipped") is not None or case.find("failure") is not None
                 or case.find("error") is not None for case in cases):
            passed = False
            notes += " A selected conformance test was skipped or failed in JUnit."
    notes += " Sonobuoy counts include suite lifecycle hooks; the unit is reported cases, not selected e2e tests."
    if failed_tests:
        notes += " Failed: " + "; ".join(failed_tests[:20]) + ("; and more." if len(failed_tests) > 20 else ".")
    return {"name": name, "status": "passed" if passed else "failed",
            "passed": counts.get("passed"), "failed": counts.get("failed"), "skipped": counts.get("skipped"),
            "unit": "reported cases", "score": None, "notes": notes}


def pss(directory):
    data = read_json(directory / "results.json")
    if not isinstance(data, list) or not data:
        return missing("Pod Security Standards", "checks", "No admission results were recorded.")
    passed = sum(item.get("passed") is True for item in data)
    failed = len(data) - passed
    return {"name": "Pod Security Standards", "status": "passed" if passed == 4 and failed == 0 else "failed",
            "passed": passed, "failed": failed, "skipped": 0, "unit": "checks", "score": None,
            "notes": "Checks baseline enforcement, restricted warnings and explicit restricted admission."}


def kube_bench_totals(data):
    """kube-bench writes one object, or a list of objects for older
    versions; both carry Totals."""
    totals = {"total_pass": 0, "total_fail": 0, "total_warn": 0, "total_info": 0}
    for item in data if isinstance(data, list) else [data]:
        for key in totals:
            totals[key] += int((item.get("Totals") or {}).get(key, 0))
    return totals


def kube_bench(directory):
    benchmark = (directory / "benchmark").read_text().strip() if (directory / "benchmark").exists() else "?"
    name = f"CIS Kubernetes Benchmark (kube-bench, {benchmark})"
    totals = {"total_pass": 0, "total_fail": 0, "total_warn": 0, "total_info": 0}
    nodes = []
    for role in ("controlplane", "worker"):
        data = read_json(directory / f"{role}.json")
        meta = read_json(directory / f"{role}.meta.json") or {}
        if not data:
            return missing(name, "checks", f"kube-bench left no results on the {role} node; the job log shows why.")
        node_totals = kube_bench_totals(data)
        if not sum(node_totals.values()):
            return missing(name, "checks", f"kube-bench recorded no checks on the {role} node.")
        for key in totals:
            totals[key] += node_totals[key]
        nodes.append(f"{role} node {meta.get('node', '?')} ({meta.get('targets', '?')}): "
                     f"{node_totals['total_pass']} passed, {node_totals['total_fail']} failed, "
                     f"{node_totals['total_warn']} warnings")

    scored = totals["total_pass"] + totals["total_fail"]
    score = round(100 * totals["total_pass"] / scored, 1) if scored else None
    notes = (f"{score}% of the checks that kube-bench decided passed. " if score is not None else "")
    notes += ("Skipped counts the warnings: checks that kube-bench cannot decide automatically and leaves "
             "for a person to review. The benchmark was written for clusters set up with kubeadm, so "
             "checks that look for files in kubeadm locations fail where HeimdallOS keeps the setting "
             "elsewhere. Applicability annotations in cis-exceptions.yaml do not change these raw counts. " + "; ".join(nodes) + ".")
    return {"name": name, "status": "failed" if totals["total_fail"] else "passed",
            "passed": totals["total_pass"], "failed": totals["total_fail"], "skipped": totals["total_warn"],
            "unit": "checks", "score": score, "notes": notes}


def control_status(control):
    status = control.get("status")
    if isinstance(status, dict):
        status = status.get("status")
    if not status and isinstance(control.get("statusInfo"), dict):
        status = control["statusInfo"].get("status")
    return status or "unknown"


def kubescape(path, framework=None):
    combined = framework is not None
    framework = framework or path.stem
    data = read_json(path)
    name = KUBESCAPE_NAMES.get(framework, f"Kubescape: CIS Kubernetes Benchmark ({framework})"
                               if framework.startswith("cis-") else f"Kubescape: {framework}")
    if not data:
        return missing(name, "controls", "Kubescape left no results; the job log shows why.")

    details = data.get("summaryDetails") or {}
    frameworks = details.get("frameworks") or []
    entry = next((f for f in frameworks if f.get("name", "").lower() == framework.lower()), {})
    if combined and not entry:
        return missing(name, "controls", "The requested framework is absent from Kubescape results.")
    score = entry.get("complianceScore", entry.get("score", details.get("complianceScore", details.get("score"))))
    controls = entry.get("controls") or ({} if combined else details.get("controls")) or {}
    if not controls:
        return missing(name, "controls", "Kubescape JSON contained no control results.")
    statuses = [control_status(c) for c in controls.values()]
    passed, failed = statuses.count("passed"), statuses.count("failed")
    skipped = len(statuses) - passed - failed
    notes = (f"Compliance score {score:.1f}%, as Kubescape computes it from the resources that pass each control. "
             if isinstance(score, (int, float)) else "")
    notes += ("Counts are controls. A control is skipped when it needs a manual review or "
              "applies to nothing in the cluster, or lacks required host sensor data.")
    return {"name": name, "status": "failed" if failed else "passed",
            "passed": passed, "failed": failed, "skipped": skipped, "unit": "controls",
            "score": round(score, 1) if isinstance(score, (int, float)) else None, "notes": notes}


def markdown(summary):
    lines = [f"## Compliance of {summary.get('version', '?')}", ""]
    context = summary.get("context", {})
    cluster = summary.get("cluster") or {}
    lines.append(f"Installer `{context.get('installer', '?')}`, commit `{context.get('commit', '?')}`, "
                 f"Kubernetes {context.get('kubernetes', '?')}, "
                 f"{cluster.get('controlplanes', '?')} control planes and {cluster.get('workers', '?')} workers in QEMU.")
    lines += ["", "| Suite | Status | Passed | Failed | Skipped | Score |", "|---|---|---|---|---|---|"]
    for s in summary["suites"]:
        def cell(value):
            return "-" if value is None else str(value)
        score = "-" if s.get("score") is None else f"{s['score']}%"
        lines.append(f"| {s['name']} | {s['status']} | {cell(s['passed'])} | {cell(s['failed'])} | "
                     f"{cell(s['skipped'])} {s['unit']} | {score} |")
    lines += ["", "### Notes", ""]
    for s in summary["suites"]:
        lines.append(f"- {s['name']}: {s['notes']}")
    return "\n".join(lines) + "\n"


def main():
    if len(sys.argv) != 2:
        raise SystemExit(f"usage: {sys.argv[0]} <results-dir>")
    results = pathlib.Path(sys.argv[1])
    context = read_json(results / "context.json") or {}

    conformance_suite = hydrophone(results / "hydrophone") if context.get("backend") == "hydrophone" else conformance(results / "sonobuoy")
    suites = [conformance_suite, pss(results / "pss"), kube_bench(results / "kube-bench")]
    kubescape_dir = results / "kubescape"
    expected_file = kubescape_dir / "frameworks"
    frameworks = expected_file.read_text().strip().split(",") if expected_file.exists() else ["nsa", "mitre", "cis-v1.12.0"]
    combined = kubescape_dir / "results.json"
    suites += [kubescape(combined, framework) if combined.exists() else kubescape(kubescape_dir / f"{framework}.json")
               for framework in frameworks]
    if combined.exists() and (not (kubescape_dir / "exit-code").exists()
                              or (kubescape_dir / "exit-code").read_text().strip() != "0"):
        suites.append(missing("Kubescape execution", "controls", "The combined scan did not finish successfully."))
    required_suites = list(suites)
    for name, why in (
        ("DISA STIG", "Not covered: no reviewed DISA STIG policy source is available, and the pinned Kubescape catalog provides none. No substitute framework is counted as DISA STIG."),
        ("FIPS 140-3 userspace", "Not run: optional builds and booted per-service mode checks remain in docs/design/fips-userspace.md."),
    ):
        gap = missing(name, "checks", why)
        gap["status"] = "not-run"
        suites.append(gap)

    summary = {
        "format": FORMAT,
        "version": context.get("version"),
        "commit": context.get("commit"),
        "context": context,
        "cluster": read_json(results / "cluster.json"),
        "suites": suites,
    }
    (results / "summary.json").write_text(json.dumps(summary, indent=2) + "\n", encoding="utf-8")
    sys.stdout.write(markdown(summary))

    conformance_passed = suites[0]["status"] == "passed"
    tools_reported = all(s["passed"] is not None or s["failed"] is not None for s in required_suites)
    return 0 if conformance_passed and suites[1]["status"] == "passed" and tools_reported else 1


if __name__ == "__main__":
    sys.exit(main())
