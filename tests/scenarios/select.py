#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Select a bounded PR set or all nightly scenarios; keep quarantine explicit."""
import json
import os
from pathlib import Path
import re
import subprocess
import yaml

root = Path("tests/scenarios")
pattern = os.environ.get("PATTERN", "")
quarantine = yaml.safe_load((root / "quarantine.yaml").read_text()) or {}
selected = None
if os.environ.get("GITHUB_EVENT_NAME") == "pull_request":
    event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text())
    number = event["pull_request"]["number"]
    pages = json.loads(subprocess.check_output([
        "gh", "api", "--paginate", "--slurp",
        f"repos/{os.environ['GITHUB_REPOSITORY']}/pulls/{number}/files?per_page=100",
    ], text=True))
    paths = [path for page in pages for item in page
             for path in (item["filename"], item.get("previous_filename", "")) if path]
    selected = set()
    for path in paths:
        if path.startswith(("pkg/machinery/config/configpatcher/", "pkg/machinery/config/configloader/")):
            selected.add("config.targeted-patches")
        if "etcd" in path:
            selected.add("etcd.partition")
        if any(part in path for part in ("config/", "nodeapi/", "patch")):
            selected.update(("config.bad-patch-rollback", "lifecycle.reboot-under-load"))
        if path.startswith(("api/", "pkg/machinery/api/", "internal/app/apid/")):
            selected.update(("config.bad-patch-rollback", "lifecycle.reboot-under-load"))
        if any(part in path for part in ("upgrade", "installer", "boot", "reset", "machined")):
            selected.add("lifecycle.reboot-under-load")
        if path.startswith(("tests/scenarios/", "hack/heimdall/")) or path == ".github/workflows/heimdall-scenarios.yaml":
            selected.update(("config.bad-patch-rollback", "lifecycle.reboot-under-load"))
    selected = set(sorted(selected - quarantine.keys())[:2])
picked = []
for path in sorted(root.rglob("*.yaml")):
    doc = yaml.safe_load(path.read_text()) or {}
    if not isinstance(doc, dict) or "id" not in doc:
        continue
    identity = doc["id"]
    if selected is not None and identity not in selected:
        continue
    if not pattern and ("nightly" not in doc.get("schedule", []) or identity in quarantine):
        continue
    if re.search(pattern or ".", identity):
        picked.append({"id": identity, "path": str(path), "net": 20 + len(picked)})
print(json.dumps(picked, indent=2))
with open(os.environ["GITHUB_OUTPUT"], "a") as out:
    out.write("matrix=" + json.dumps({"include": picked}, separators=(",", ":")) + "\n")
