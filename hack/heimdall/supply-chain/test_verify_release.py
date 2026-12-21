# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Exercise the publication gate with failures at each trust boundary."""

import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parents[1] / "verify-release.sh"


class ReleaseVerification(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.log = self.root / "calls"
        cosign = self.bin / "cosign"
        cosign.write_text(
            '#!/bin/sh\n'
            'printf "%s\\n" "$*" >> "$CALL_LOG"\n'
            'if [ "$1" = "${REJECT_COMMAND:-}" ]; then exit 1; fi\n'
        )
        cosign.chmod(0o755)
        self.env = dict(os.environ, PATH=f"{self.bin}:{os.environ['PATH']}",
                        CALL_LOG=str(self.log))
        images = "".join(
            f"ghcr.io/heimdallos/{name}:v0.0.0-test.1@sha256:{'a' * 64}\n"
            for name in ("installer", "installer-base", "imager")
        )
        (self.root / "images.txt").write_text(images)
        self.manifests()

    def manifests(self):
        content = (self.root / "images.txt").read_bytes()
        for algorithm in ("sha256", "sha512"):
            digest = hashlib.new(algorithm, content).hexdigest()
            (self.root / f"{algorithm}sum.txt").write_text(f"{digest}  images.txt\n")

    def verify(self, rejected_command=""):
        return subprocess.run(
            ["bash", str(SCRIPT), str(self.root), "https://example.test/workflow@refs/tags/test"],
            env=dict(self.env, REJECT_COMMAND=rejected_command),
            capture_output=True, text=True, check=False,
        )

    def test_verifies_every_image_and_the_installer_attestation(self):
        result = self.verify()
        self.assertEqual(result.returncode, 0, result.stderr)
        calls = self.log.read_text().splitlines()
        self.assertEqual(sum(call.startswith("verify ") for call in calls), 3)
        self.assertEqual(sum(call.startswith("verify-blob ") for call in calls), 3)
        self.assertEqual(sum(call.startswith("verify-attestation ") for call in calls), 1)
        self.assertTrue(all("--certificate-identity https://example.test/workflow@refs/tags/test" in call
                            for call in calls))
        self.assertTrue(all("--certificate-oidc-issuer https://token.actions.githubusercontent.com" in call
                            for call in calls))

    def test_stops_on_each_signature_failure(self):
        for command in ("verify-blob", "verify", "verify-attestation"):
            with self.subTest(command=command):
                self.assertNotEqual(self.verify(command).returncode, 0)

    def test_rejects_modified_file(self):
        with (self.root / "images.txt").open("a") as output:
            output.write("tampered\n")
        self.assertNotEqual(self.verify().returncode, 0)

    def test_requires_an_installer_attestation(self):
        (self.root / "images.txt").write_text(
            f"ghcr.io/heimdallos/imager:v0.0.0-test.1@sha256:{'b' * 64}\n")
        self.manifests()
        self.assertNotEqual(self.verify().returncode, 0)

    def test_rejects_an_image_without_a_digest(self):
        (self.root / "images.txt").write_text("ghcr.io/heimdallos/installer:latest\n")
        self.manifests()
        self.assertNotEqual(self.verify().returncode, 0)


if __name__ == "__main__":
    unittest.main()
