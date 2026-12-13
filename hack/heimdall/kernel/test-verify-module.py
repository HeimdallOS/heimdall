#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Exercise signature verification without pretending to load a kernel module."""
import importlib.util
import pathlib
import struct
import subprocess
import tempfile
import unittest

spec = importlib.util.spec_from_file_location(
    "verify_module", pathlib.Path(__file__).with_name("verify-module.py")
)
verifier = importlib.util.module_from_spec(spec)
spec.loader.exec_module(verifier)


class ModuleSignatureTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.directory = tempfile.TemporaryDirectory(prefix="kernel-signature-test-")
        cls.addClassCleanup(cls.directory.cleanup)
        cls.work = pathlib.Path(cls.directory.name)
        for identity in ("expected", "other"):
            subprocess.run([
                "openssl", "req", "-new", "-newkey", "rsa:2048", "-nodes",
                "-x509", "-days", "1", "-subj", f"/CN={identity}/",
                "-keyout", str(cls.work / f"{identity}.key"),
                "-out", str(cls.work / f"{identity}.pem"),
            ], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        cls.payload = b"signature container fixture; not a loadable module\n"
        (cls.work / "payload").write_bytes(cls.payload)
        subprocess.run([
            "openssl", "cms", "-sign", "-binary", "-noattr", "-nocerts",
            "-md", "sha512", "-signer", str(cls.work / "expected.pem"),
            "-inkey", str(cls.work / "expected.key"),
            "-in", str(cls.work / "payload"), "-outform", "DER",
            "-out", str(cls.work / "signature.der"),
        ], check=True)
        signature = (cls.work / "signature.der").read_bytes()
        cls.signed = cls.payload + signature + struct.pack(
            ">BBBBB3xI", 0, 0, 2, 0, 0, len(signature)
        ) + verifier.MARKER

    def check_signature(self, contents, certificate="expected.pem"):
        module = self.work / "test.ko"
        module.write_bytes(contents)
        verifier.verify(module, self.work / certificate)

    def test_accepts_expected_signer(self):
        self.check_signature(self.signed)

    def test_rejects_other_certificate(self):
        with self.assertRaises(subprocess.CalledProcessError):
            self.check_signature(self.signed, "other.pem")

    def test_rejects_modified_module(self):
        with self.assertRaises(subprocess.CalledProcessError):
            self.check_signature(b"X" + self.signed[1:])

    def test_rejects_unsigned_module(self):
        with self.assertRaises(ValueError):
            self.check_signature(self.payload)

    def test_rejects_truncated_signature(self):
        with self.assertRaises(ValueError):
            self.check_signature(self.signed[-30:])


if __name__ == "__main__":
    unittest.main()
