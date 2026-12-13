# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Publication must depend on the full conformance workflow."""

from pathlib import Path
import unittest

import yaml

ROOT = Path(__file__).resolve().parents[2]


class ReleaseGateTests(unittest.TestCase):
    def test_publication_waits_for_full_conformance(self):
        workflow = yaml.safe_load((ROOT / ".github/workflows/heimdall-release.yaml").read_text())
        jobs = workflow["jobs"]
        self.assertIn("compliance", jobs["release"]["needs"])
        self.assertNotIn("if", jobs["release"])
        self.assertEqual(jobs["compliance"]["uses"], "./.github/workflows/heimdall-compliance.yaml")
        self.assertEqual(jobs["compliance"]["with"]["mode"], "full")
        self.assertEqual(jobs["compliance"]["with"]["backend"], "hydrophone")
        self.assertNotIn("continue-on-error", jobs["compliance"])
        check = yaml.safe_load((ROOT / ".github/workflows/heimdall-compliance.yaml").read_text())
        self.assertNotIn("github.workflow", check["concurrency"]["group"])


if __name__ == "__main__":
    unittest.main()
