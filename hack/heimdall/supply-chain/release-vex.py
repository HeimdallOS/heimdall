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


# Exported OpenSSL functions that lead into X.509 path validation. An inventory whose files
# import any of them cannot support an assessment that the validation code is unreachable.
PATH_VALIDATION_ENTRY_POINTS = {
    "X509_verify_cert", "X509_STORE_CTX_verify", "X509v3_addr_validate_path",
    "X509v3_addr_validate_resource_set", "PKCS7_verify", "CMS_verify", "OCSP_basic_verify",
    "TS_RESP_verify_response", "TS_RESP_verify_token",
}
ROOTFS_PRODUCT = "pkg:generic/heimdallos"


def unreachable_entry_points(evidence):
    """Return the entry points an inventory must not import for the evidence to hold."""
    entry_points = set(evidence["entry_points"])
    if not entry_points or not entry_points <= PATH_VALIDATION_ENTRY_POINTS:
        raise ValueError("rootfs evidence must name known X.509 path validation entry points")
    return entry_points


def bind_identical_rootfs(catalog, evidence, inventories):
    """Assess the root filesystem SBOM of a build whose OpenSSL consumers were all reviewed.

    The statements name the SBOM version, not an image digest: grype applies VEX to the root
    filesystem SBOM only through its source. They are produced here, never kept in the catalog,
    and only when the inventory of every architecture equals the reviewed one byte for byte.
    """
    result = copy.deepcopy(catalog)
    if not inventories:
        return result
    entry_points = unreachable_entry_points(evidence)
    versions = set()
    for inventory in inventories:
        if inventory.get("inventory") != evidence["inventories"].get(inventory.get("arch")):
            return result
        for path, file in inventory["inventory"]["files"].items():
            if entry_points & set(file["imports"]):
                raise ValueError(f"{path} imports X.509 path validation; the rootfs evidence does not hold")
        versions.add(inventory["sbom_version"])
    if len(versions) != 1:
        raise ValueError("rootfs inventories must come from one build")
    version = versions.pop()
    if not re.fullmatch(r"v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?", version):
        raise ValueError("the rootfs SBOM version must be a v-prefixed semantic version")
    for vulnerability in evidence["vulnerabilities"]:
        result["statements"].append({
            "vulnerability": {"name": vulnerability["cve"]},
            "products": [{"@id": f"{ROOTFS_PRODUCT}@{version}"}],
            "status": "not_affected",
            "justification": "vulnerable_code_not_in_execute_path",
            "impact_statement": vulnerability["impact_statement"],
        })
    return result


def release_document(catalog, version, rootfs_version=None):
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
            if rootfs_version and product.get("@id") == f"{ROOTFS_PRODUCT}@{rootfs_version}":
                continue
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


def is_rootfs_evidence(evidence):
    return "inventories" in evidence


if __name__ == "__main__":
    if len(sys.argv) == 5:
        raise SystemExit("usage: release-vex.py <assessments.json> <release-version> <output.json> "
                         "[evidence.json... inventories.jsonl]")
    try:
        catalog = json.loads(Path(sys.argv[1]).read_text())
        for statement in catalog["statements"]:
            if any(product.get("@id", "").startswith(ROOTFS_PRODUCT) for product in statement.get("products", [])):
                raise ValueError("maintained assessments must not name the root filesystem SBOM; bind evidence instead")
        rootfs_version = None
        if len(sys.argv) > 5:
            inventories = [json.loads(line) for line in Path(sys.argv[-1]).read_text().splitlines()]
            kernels = [line for line in inventories if "kernels" in line]
            rootfs = [line for line in inventories if "inventory" in line]
            for path in sys.argv[4:-1]:
                evidence = json.loads(Path(path).read_text())
                if is_rootfs_evidence(evidence):
                    bound = bind_identical_rootfs(catalog, evidence, rootfs)
                    if bound is not catalog and bound != catalog:
                        rootfs_version = rootfs[0]["sbom_version"]
                    catalog = bound
                else:
                    catalog = bind_identical_kernels(catalog, evidence, kernels)
        document = release_document(catalog, sys.argv[2], rootfs_version)
    except (ValueError, OSError, KeyError) as error:
        raise SystemExit(f"cannot generate release VEX: {error}") from error
    Path(sys.argv[3]).write_text(json.dumps(document, indent=2) + "\n")
