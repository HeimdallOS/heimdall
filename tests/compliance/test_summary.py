# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Missing evidence and skipped conformance must not produce a passing gate."""

import importlib.util
import json
from pathlib import Path
import tempfile
import unittest

SPEC = importlib.util.spec_from_file_location(
    "summary", Path(__file__).resolve().parents[2] / "hack/heimdall/compliance/summary.py")
summary = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(summary)


class EvidenceTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        (self.directory / "exit-code").write_text("0\n")

    def test_missing_junit_fails(self):
        self.assertEqual(summary.hydrophone(self.directory)["status"], "failed")

    def test_skipped_conformance_fails(self):
        (self.directory / "junit_01.xml").write_text(
            '<testsuite><testcase name="[Conformance] selected"><skipped/></testcase></testsuite>')
        self.assertEqual(summary.hydrophone(self.directory)["status"], "failed")

    def test_unselected_skips_do_not_fail(self):
        (self.directory / "junit_01.xml").write_text(
            '<testsuite><testcase name="[Conformance] selected"/>'
            '<testcase name="outside selection"><skipped/></testcase></testsuite>')
        result = summary.hydrophone(self.directory)
        self.assertEqual(result["status"], "passed")
        self.assertEqual(result["passed"], 1)

    def test_empty_sonobuoy_run_fails(self):
        (self.directory / "results.txt").write_text('Status: passed\nPassed: 0\nFailed: 0\nSkipped: 0\n')
        self.assertEqual(summary.conformance(self.directory)["status"], "failed")

    def test_partial_pss_evidence_fails(self):
        (self.directory / "results.json").write_text(json.dumps([{"passed": True}]))
        self.assertEqual(summary.pss(self.directory)["status"], "failed")


if __name__ == "__main__":
    unittest.main()
