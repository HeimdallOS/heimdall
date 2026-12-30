#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Create a release document without broadening maintained VEX assessments."""

import copy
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


def bind_identical_kernels(catalog, evidence, inventories):
    """Extend reviewed assessments only when every embedded kernel byte matches."""
    result = copy.deepcopy(catalog)
    for inventory in inventories:
        if inventory.get("kernels") != evidence["kernels"]:
            continue
        product = inventory["image"]
        if not re.fullmatch(r"pkg:oci/imager@sha256:[0-9a-f]{64}\?repository_url=ghcr.io%2Fheimdallos%2Fimager", product):
            raise ValueError("kernel evidence must name an exact HeimdallOS imager digest")
        for statement in result["statements"]:
            if statement["vulnerability"]["name"] not in {record["cve"] for record in evidence["records"]}:
                continue
            for baseline in list(statement["products"]):
                if baseline["@id"] == evidence["image"] and product != baseline["@id"]:
                    bound = copy.deepcopy(baseline)
                    bound["@id"] = product
                    statement["products"].append(bound)
    return result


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
    if len(sys.argv) == 5:
        raise SystemExit("usage: release-vex.py <assessments.json> <release-version> <output.json> [kernel-evidence.json... inventories.jsonl]")
    try:
        catalog = json.loads(Path(sys.argv[1]).read_text())
        if len(sys.argv) > 5:
            inventories = [json.loads(line) for line in Path(sys.argv[-1]).read_text().splitlines()]
            for evidence in sys.argv[4:-1]:
                catalog = bind_identical_kernels(catalog, json.loads(Path(evidence).read_text()), inventories)
        document = release_document(catalog, sys.argv[2])
    except (ValueError, OSError) as error:
        raise SystemExit(f"cannot generate release VEX: {error}") from error
    Path(sys.argv[3]).write_text(json.dumps(document, indent=2) + "\n")
