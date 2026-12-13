#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Package successful full-run evidence for maintainer review, never submit it."""

import json
from pathlib import Path
import re
import shutil
import sys


def package(results):
    summary = json.loads((results / "summary.json").read_text())
    context = summary["context"]
    if context.get("mode") != "certified-conformance" or summary["suites"][0]["status"] != "passed":
        raise SystemExit("A passing full conformance run is required for a submission folder")
    version = context["kubernetes"]
    match = re.fullmatch(r"v(\d+)\.(\d+)\.\d+", version)
    if not match:
        raise SystemExit(f"A stable Kubernetes version is required, got {version!r}")
    source = results / "hydrophone" if context.get("backend") == "hydrophone" else results / "sonobuoy/plugin/plugins/e2e/results/global"
    for name in ("e2e.log", "junit_01.xml"):
        if not (source / name).is_file() or (source / name).stat().st_size == 0:
            raise SystemExit(f"Missing conformance evidence: {source / name}")
    target = results / "submission" / f"v{match[1]}.{match[2]}" / "heimdallos"
    target.mkdir(parents=True, exist_ok=True)
    for name in ("e2e.log", "junit_01.xml"):
        shutil.copyfile(source / name, target / name)
    product = {
        "vendor": "REQUIRES_MAINTAINER_REVIEW",
        "name": "HeimdallOS", "version": context["version"],
        "website_url": "https://heimdallos.github.io/",
        "repo_url": "https://github.com/HeimdallOS/heimdall",
        "documentation_url": "https://heimdallos.github.io/docs/",
        "type": "distribution",
        "description": "An API-managed immutable operating system for Kubernetes.",
        "contact_email_address": "REQUIRES_MAINTAINER_REVIEW",
    }
    # JSON is a YAML subset and quotes release metadata without interpolation.
    (target / "PRODUCT.yaml").write_text(json.dumps(product, indent=2) + "\n")
    (target / "README.md").write_text(
        "# HeimdallOS Kubernetes conformance\n\n"
        "Draft evidence package. A maintainer must supply the legal vendor and contact, "
        "confirm CNCF participation and review the results before submission.\n\n"
        f"Run: {context['run_url']}\n\n"
        f"Installer: `{context['installer']}`\n\n"
        f"Source commit: `{context['commit']}`\n\n"
        "To reproduce, dispatch `heimdall-compliance.yaml` in HeimdallOS/heimdall "
        f"with version `{context['version']}`, commit `{context['commit']}`, "
        f"backend `{context['backend']}` and mode `certified-conformance`. "
        "The workflow builds the matching CLI and CNI bundle, boots the QEMU "
        "cluster and runs the full conformance selection. The cluster topology "
        "and Kubernetes version are in the compliance-results artifact.\n"
    )
    print(target)


if __name__ == "__main__":
    package(Path(sys.argv[1]))
