# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
import copy
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[3]
HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("release_vex", HERE / "release-vex.py")
vex = importlib.util.module_from_spec(spec)
spec.loader.exec_module(vex)


class VexAssessment(unittest.TestCase):
    def setUp(self):
        self.catalog = json.loads((ROOT / "security/vex/assessments.json").read_text())

    def test_keeps_the_assessed_digest_and_status(self):
        before = copy.deepcopy(self.catalog)
        result = vex.release_document(self.catalog, "v0.0.0-test.1")
        self.assertEqual(result["statements"], before["statements"])
        self.assertEqual(self.catalog, before)
        self.assertIn("v0.0.0-test.1", result["@id"])

    def test_rejects_unsupported_exemptions(self):
        statement = self.catalog["statements"][0]
        statement["status"] = "not_affected"
        statement.pop("justification", None)
        with self.assertRaises(ValueError):
            vex.release_document(self.catalog, "v0.0.0-test.1")

    def test_rejects_a_tag_wide_assessment(self):
        self.catalog["statements"][0]["products"] = [{"@id": "pkg:oci/imager@latest"}]
        with self.assertRaises(ValueError):
            vex.release_document(self.catalog, "v0.0.0-test.1")


    def test_only_identical_kernel_bytes_extend_an_assessment(self):
        evidence = json.loads((ROOT / "security/vex/kernel-7.3.8-evidence.json").read_text())
        product = evidence["image"].replace("9bd2dc37b0adfc2a3312b13a76d182b24f669b40485468b41187388f2cda9433", "a" * 64)
        inventory = {"image": product, "kernels": dict(evidence["kernels"])}
        bound = vex.bind_identical_kernels(self.catalog, evidence, [inventory])
        self.assertEqual(bound["statements"][0]["products"][-1]["@id"], product)
        inventory["kernels"]["usr/install/amd64/vmlinuz"] = "b" * 64
        self.assertEqual(vex.bind_identical_kernels(self.catalog, evidence, [inventory]), self.catalog)
        inventory["kernels"] = {}
        self.assertEqual(vex.bind_identical_kernels(self.catalog, evidence, [inventory]), self.catalog)

    def test_each_kernel_evidence_extends_only_its_own_assessments(self):
        old = json.loads((ROOT / "security/vex/kernel-7.3.8-evidence.json").read_text())
        new = json.loads((ROOT / "security/vex/kernel-7.3.10-evidence.json").read_text())
        product = "pkg:oci/imager@sha256:" + "c" * 64 + "?repository_url=ghcr.io%2Fheimdallos%2Fimager"
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "inventories.jsonl").write_text(json.dumps({"image": product, "kernels": new["kernels"]}) + "\n")
            subprocess.run(
                ["python3", str(HERE / "release-vex.py"), str(ROOT / "security/vex/assessments.json"), "v0.0.0-test.1",
                 str(root / "release.json"), str(ROOT / "security/vex/kernel-7.3.8-evidence.json"),
                 str(ROOT / "security/vex/kernel-7.3.10-evidence.json"), str(root / "inventories.jsonl")],
                check=True,
            )
            document = json.loads((root / "release.json").read_text())
        bound = {s["vulnerability"]["name"] for s in document["statements"] if any(p["@id"] == product for p in s["products"])}
        self.assertEqual(bound, {record["cve"] for record in new["records"]})
        self.assertFalse(bound & {record["cve"] for record in old["records"]})

    ROOTFS_FILES = {
        "usr/lib/libkmod.so.2": {"sha256": "a" * 64, "needed": ["libcrypto.so.4"], "imports": ["d2i_PKCS7_bio"]},
    }

    def rootfs_evidence(self):
        return {
            "entry_points": ["X509_verify_cert", "PKCS7_verify"],
            "vulnerabilities": [{"cve": "CVE-2026-120664", "impact_statement": "No file imports X509_verify_cert (https://example.org)."}],
            "inventories": {"amd64": {"files": copy.deepcopy(self.ROOTFS_FILES), "libraries": {"usr/lib/libcrypto.so.4": "b" * 64}}},
        }

    def rootfs_inventory(self, evidence, version="v1.15.0-heimdall.5"):
        return {"sbom_version": version, "arch": "amd64", "inventory": copy.deepcopy(evidence["inventories"]["amd64"])}

    def test_a_reviewed_rootfs_assesses_its_own_sbom_version(self):
        evidence = self.rootfs_evidence()
        bound = vex.bind_identical_rootfs(self.catalog, evidence, [self.rootfs_inventory(evidence)])
        statement = bound["statements"][-1]
        self.assertEqual(statement["products"], [{"@id": "pkg:generic/heimdallos@v1.15.0-heimdall.5"}])
        self.assertEqual(statement["status"], "not_affected")
        vex.release_document(bound, "v1.15.0-heimdall.5", "v1.15.0-heimdall.5")
        with self.assertRaises(ValueError):
            vex.release_document(bound, "v1.15.0-heimdall.5")

    def test_a_changed_file_or_library_drops_the_rootfs_assessment(self):
        evidence = self.rootfs_evidence()
        for change in ("file", "library", "new file"):
            inventory = self.rootfs_inventory(evidence)
            if change == "file":
                inventory["inventory"]["files"]["usr/lib/libkmod.so.2"]["sha256"] = "c" * 64
            elif change == "library":
                inventory["inventory"]["libraries"]["usr/lib/libcrypto.so.4"] = "c" * 64
            else:
                inventory["inventory"]["files"]["usr/bin/curl"] = {"sha256": "d" * 64, "needed": ["libssl.so.4"], "imports": []}
            self.assertEqual(vex.bind_identical_rootfs(self.catalog, evidence, [inventory]), self.catalog, change)

    def test_an_unreviewed_architecture_drops_the_rootfs_assessment(self):
        evidence = self.rootfs_evidence()
        other = self.rootfs_inventory(evidence)
        other["arch"] = "arm64"
        self.assertEqual(vex.bind_identical_rootfs(self.catalog, evidence, [self.rootfs_inventory(evidence), other]), self.catalog)

    def test_reviewed_evidence_that_imports_path_validation_is_rejected(self):
        evidence = self.rootfs_evidence()
        evidence["inventories"]["amd64"]["files"]["usr/lib/libkmod.so.2"]["imports"].append("PKCS7_verify")
        with self.assertRaises(ValueError):
            vex.bind_identical_rootfs(self.catalog, evidence, [self.rootfs_inventory(evidence)])

    def test_the_catalog_cannot_name_the_rootfs_sbom(self):
        self.catalog["statements"][0]["products"] = [{"@id": "pkg:generic/heimdallos@v1.15.0-heimdall.5"}]
        with self.assertRaises(ValueError):
            vex.release_document(self.catalog, "v1.15.0-heimdall.5")


class ScannerGate(unittest.TestCase):
    def test_runs_both_scanners_for_every_sbom_after_a_failure(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "assessment.json").write_text("{}")
            for image in ("installer", "imager"):
                (root / f"{image}.spdx.json").write_text("{}")
            for tool in ("grype", "trivy"):
                executable = root / tool
                executable.write_text('#!/bin/sh\nprintf "%s\\n" "$0 $*" >> "$CALLS"\nexit 2\n')
                executable.chmod(0o755)
            env = dict(os.environ, PATH=f"{root}:{os.environ['PATH']}", CALLS=str(root / "calls"))
            result = subprocess.run(["bash", str(HERE / "scan-sboms.sh"), str(root), str(root / "assessment.json")], env=env, check=False)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(len((root / "calls").read_text().splitlines()), 4)

    def test_rejects_missing_scan_inputs(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "assessment.json").write_text("{}")
            result = subprocess.run(["bash", str(HERE / "scan-sboms.sh"), str(root), str(root / "assessment.json")], capture_output=True, check=False)
            self.assertNotEqual(result.returncode, 0)


if __name__ == "__main__":
    unittest.main()
