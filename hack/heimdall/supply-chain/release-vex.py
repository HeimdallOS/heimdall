#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Create a release document without broadening maintained VEX assessments."""

import datetime
import json
from pathlib import Path
import re
import sys

JUSTIFICATIONS = {
    "component_not_present", "vulnerable_code_not_present",
    "vulnerable_code_not_in_execute_path", "vulnerable_code_cannot_be_controlled_by_adversary",
    "inline_mitigations_already_exist",
}


def release_document(catalog, version):
    if not re.fullmatch(r"v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?", version):
        raise ValueError("release version must be a v-prefixed semantic version")
    if catalog.get("@context") != "https://openvex.dev/ns/v0.2.0":
        raise ValueError("maintained assessments must use OpenVEX 0.2.0")
    if not catalog.get("statements"):
        raise ValueError("maintained VEX must contain an assessment; do not invent one to pass this check")
    for statement in catalog["statements"]:
        if not statement.get("products") or not statement.get("vulnerability", {}).get("name"):
            raise ValueError("every assessment must identify its vulnerability and products")
        for product in statement["products"]:
            if not re.search(r"@sha256(?::|%3[Aa])[0-9a-f]{64}(?:\?|$)", product.get("@id", "")):
                raise ValueError("assessments must identify products by exact image digest")
        if statement.get("status") not in {"not_affected", "affected", "fixed", "under_investigation"}:
            raise ValueError("invalid OpenVEX status")
        if statement["status"] == "not_affected":
            if statement.get("justification") not in JUSTIFICATIONS or "https://" not in statement.get("impact_statement", ""):
                raise ValueError("not_affected needs a justification and an impact statement linking to evidence")
        if statement["status"] == "affected" and not statement.get("action_statement"):
            raise ValueError("affected assessments need a remediation action")
    document = dict(catalog)
    document["@id"] = f"https://github.com/HeimdallOS/heimdall/releases/tag/{version}#openvex"
    document["timestamp"] = datetime.datetime.now(datetime.timezone.utc).isoformat().replace("+00:00", "Z")
    document["version"] = 1
    return document


if __name__ == "__main__":
    if len(sys.argv) != 4:
        raise SystemExit("usage: release-vex.py <assessments.json> <release-version> <output.json>")
    try:
        document = release_document(json.loads(Path(sys.argv[1]).read_text()), sys.argv[2])
    except (ValueError, OSError) as error:
        raise SystemExit(f"cannot generate release VEX: {error}") from error
    Path(sys.argv[3]).write_text(json.dumps(document, indent=2) + "\n")
