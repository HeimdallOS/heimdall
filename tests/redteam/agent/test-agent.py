#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Exercise provider selection without credentials, Docker, or a model call."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("run-agent.sh").resolve()


class ProviderTests(unittest.TestCase):
    def run_round(self, tokens, enabled="true"):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            bin_dir = root / "bin"
            bin_dir.mkdir()
            for name, body in {
                "chown": "exit 0",
                "docker": 'printf "%s\\n" "$@" > "$ARG_LOG"',
            }.items():
                file = bin_dir / name
                file.write_text("#!/bin/sh\n" + body + "\n")
                file.chmod(0o755)
            stand = root / "stand"
            stand.mkdir()
            (stand / "stand.json").write_text(json.dumps({"cidr": "10.15.0.0/24"}))
            log = root / "args"
            env = {"PATH": str(bin_dir) + ":" + os.environ["PATH"],
                   "RUN_AGENT": enabled, "ARG_LOG": str(log), "TALOSCTL": "/bin/true"}
            env.update(tokens)
            subprocess.run(["bash", str(SCRIPT), "v1.15", str(stand), str(root / "out")],
                           env=env, check=True, capture_output=True, timeout=10)
            return log.read_text() if log.exists() else ""

    def test_no_token_skips_docker(self):
        self.assertEqual(self.run_round({}), "")

    def test_nightly_skips_even_with_token(self):
        self.assertEqual(self.run_round({"CLAUDE_CODE_OAUTH_TOKEN": "fixture"}, "false"), "")

    def test_claude_takes_precedence(self):
        args = self.run_round({"CLAUDE_CODE_OAUTH_TOKEN": "fixture", "COPILOT_GITHUB_TOKEN": "fixture"})
        self.assertIn("AGENT_PROVIDER=claude", args)
        self.assertIn("claude-sonnet-5-5", args)
        self.assertIn("--max-turns", args)

    def test_copilot_runs_without_claude(self):
        args = self.run_round({"COPILOT_GITHUB_TOKEN": "fixture"})
        self.assertIn("AGENT_PROVIDER=copilot", args)
        self.assertIn("--disable-builtin-mcps", args)
        self.assertIn("claude-sonnet-5-5", args)


if __name__ == "__main__":
    unittest.main()
