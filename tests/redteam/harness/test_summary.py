# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Public reports must distinguish completed, skipped, and failed attempts."""
import json
from pathlib import Path
import tempfile
import unittest

from harness.summary import line_summary, report


class SummaryTests(unittest.TestCase):
    def test_agent_records_preserve_line_and_exit_status(self):
        with tempfile.TemporaryDirectory() as root:
            agent = Path(root) / "agent"
            agent.mkdir()
            (agent / "attempts.jsonl").write_text('{"technique":"T1046"}\n')
            (agent / "ran").write_text("mission-reader")
            (agent / "exit-status").write_text("1\n")
            stand = Path(root) / "stand.json"
            stand.write_text(json.dumps({"imager":"ghcr.io/heimdallos/imager:v1.15.0-rc.2"}))
            summary = line_summary(root, "v1.15", str(stand))
            self.assertEqual(summary["images"]["imager"], "ghcr.io/heimdallos/imager:v1.15.0-rc.2")
            self.assertEqual(summary["line"], "v1.15")
            self.assertEqual(summary["agent_exit_status"], 1)
            self.assertEqual(summary["agent_attempts"], 1)

    def test_errors_and_timeouts_are_not_passes(self):
        for code, expected in [(0, "passed"), (1, "failed"), (124, "skipped"), (None, "failed")]:
            with self.subTest(code=code), tempfile.TemporaryDirectory() as root:
                folder = Path(root) / "v1.15"
                folder.mkdir()
                summary = {"line":"v1.15", "attempts":1, "deterministic":{"pass":0,"fail":0,"error":1,"info":0},
                           "findings":{}, "techniques":[], "agent_ran":True, "agent_exit_status":code, "agent_attempts":0}
                (folder / "summary.json").write_text(json.dumps(summary))
                suites = report(root, "a" * 40, [], "main", [])["suites"]
                self.assertEqual(suites[0]["status"], "failed")
                self.assertEqual(suites[0]["failed"], 1)
                self.assertEqual(suites[1]["status"], expected)
                self.assertIsNone(suites[1]["passed"])


if __name__ == "__main__":
    unittest.main()
