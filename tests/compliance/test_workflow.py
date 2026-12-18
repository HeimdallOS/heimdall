# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Run the actual summary step with absent evidence to catch a false green gate."""

import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

import yaml

ROOT = Path(__file__).resolve().parents[2]


class WorkflowGateTests(unittest.TestCase):
    def test_release_call_requires_explicit_image_identity(self):
        workflow = yaml.safe_load((ROOT / ".github/workflows/heimdall-compliance.yaml").read_text())
        events = workflow["on"]
        self.assertNotIn("workflow_run", events)
        inputs = events["workflow_call"]["inputs"]
        self.assertTrue(inputs["version"]["required"])
        self.assertTrue(inputs["commit"]["required"])
        self.assertNotIn("github.workflow", workflow["concurrency"]["group"])

    def test_missing_evidence_fails_the_workflow_shell(self):
        workflow = yaml.safe_load((ROOT / ".github/workflows/heimdall-compliance.yaml").read_text())
        step = next(item for item in workflow["jobs"]["compliance"]["steps"]
                    if item["name"] == "summarise the results")
        explicit_bash = workflow.get("defaults", {}).get("run", {}).get("shell") == "bash"
        shell = ["bash", "-e", "-o", "pipefail"] if explicit_bash else ["bash", "-e"]
        with tempfile.TemporaryDirectory() as directory:
            results = Path(directory) / "results"
            env = dict(os.environ, RESULTS=str(results), GITHUB_STEP_SUMMARY=str(Path(directory) / "step.md"))
            completed = subprocess.run(shell + ["-c", step["run"]], cwd=ROOT, env=env,
                                       capture_output=True, text=True, check=False)
            self.assertNotEqual(completed.returncode, 0, completed.stdout + completed.stderr)
            evidence = json.loads((results / "summary.json").read_text())
            self.assertTrue(any(suite["status"] == "failed" for suite in evidence["suites"]))


if __name__ == "__main__":
    unittest.main()
