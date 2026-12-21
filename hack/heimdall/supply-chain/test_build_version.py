# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location("build_version", Path(__file__).with_name("build-version.py"))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class BuildVersion(unittest.TestCase):
    def test_release_keeps_requested_version(self):
        self.assertEqual(module.build_version("v1.15.0-heimdall.2", False, "v1.15.0-beta.1"), "v1.15.0-heimdall.2")

    def test_candidate_preserves_source_boot_compatibility(self):
        self.assertEqual(module.build_version("v0.0.0-test.42", True, "v1.15.0-beta.1"), "v1.15.0-test.42")

    def test_invalid_candidate_or_unknown_source_fails_closed(self):
        for candidate, source in [("v1.15.0", "v1.15.0"), ("v0.0.0-test.42", "unknown"), ("v0.0.0-test.42", "v0.0.0")]:
            with self.subTest(candidate=candidate, source=source), self.assertRaises(ValueError):
                module.build_version(candidate, True, source)
