#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Check inventory coverage, reproducibility, and revision isolation with a fixture."""

import json
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("inventory-naming.py").resolve()


class InventoryTest(unittest.TestCase):
    def test_revision_coverage(self):
        with tempfile.TemporaryDirectory(prefix="heimdall-naming-test-") as directory:
            root = Path(directory)
            subprocess.run(["git", "init", "-q", directory], check=True)
            fixture = root / "pkg/machinery/resources/example.go"
            fixture.parent.mkdir(parents=True)
            fixture.write_text('''const Type = "Links.net.talos.dev"
const NamespaceName resource.Namespace = "network"
const Annotation = "talos.dev/owned-labels"
const KernelParamConfig = "talos.config"
const Env = "TALOSCONFIG"
const Path = "/var/run/secrets/talos.dev"
const Proto = "talos.resource.definitions.network"
metadata.Set("runtime", "Talos")
const Image = "ghcr.io/siderolabs/talos:latest"
import "github.com/siderolabs/talos/pkg/machinery"
// Talos legacy prose
''')
            (root / "talos-empty.txt").write_text("")
            (root / "binary").write_bytes(b'\x00Talos')
            subprocess.run(["git", "add", "."], cwd=root, check=True)
            subprocess.run(["git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                            "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"], cwd=root, check=True)
            command = ["python3", str(SCRIPT)]
            first = subprocess.check_output(command, cwd=root)
            fixture.write_text("uncommitted TalosChanges")
            self.assertEqual(first, subprocess.check_output(command, cwd=root))
            result = json.loads(first)
            self.assertTrue(all(result["category_counts"].values()))
            self.assertEqual(result["binary_or_non_utf8"], ["binary"])
            self.assertTrue(any("talos-empty.txt:0" in e["locations"] for e in result["entries"]))
            self.assertTrue(any(e["identifier"] == "Talos" and e["category"] == "strings" for e in result["entries"]))


if __name__ == "__main__":
    unittest.main()
