# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location("review", Path(__file__).with_name("role-review.py"))
review = importlib.util.module_from_spec(spec)
spec.loader.exec_module(review)


class ReviewTests(unittest.TestCase):
    def test_selects_roles_for_renamed_sensitive_paths(self):
        files = [{"filename": "docs/new.md", "previous_filename": "internal/app/nodeapi/api.go", "changes": 1},
                 {"filename": ".github/workflows/test.yaml", "changes": 1}]
        self.assertEqual(review.select_roles(files), ["red-team", "security", "sre"])

    def test_api_installer_and_boot_paths_get_security_and_sre(self):
        for path in ("pkg/machinery/api/machine/machine.pb.go", "internal/app/apid/backend.go",
                     "cmd/installer/cmd/imager/root.go", "pkg/installer/exitcode/exitcode.go",
                     "internal/pkg/secureboot/tpm2/pcr.go", "internal/pkg/zboot/zboot.go",
                     "cmd/talosctl/cmd/talos/reboot.go"):
            with self.subTest(path=path):
                self.assertEqual(review.select_roles([{"filename": path, "changes": 1}]), ["security", "sre"])
        self.assertEqual(review.select_roles([{"filename": "docs/boot.md", "changes": 1}]), [])

    def test_tooling_also_gets_red_team_when_it_touches_upgrade(self):
        self.assertEqual(review.select_roles([{"filename": "hack/upgrade.sh", "changes": 1}]),
                         ["red-team", "security", "sre"])

    def test_maintainer_threshold_counts_only_other_paths(self):
        self.assertEqual(review.select_roles([{"filename": "x.go", "changes": 200}]), [])
        self.assertEqual(review.select_roles([{"filename": "x.go", "changes": 201}]), ["maintainer"])
        self.assertEqual(review.select_roles([{"filename": "hack/x.sh", "changes": 201}]), ["red-team"])

    def test_rejects_missing_or_fabricated_evidence(self):
        sources = {"a.go": "package main\n"}
        evidence = {"kind": "file", "file": "a.go", "line": 1, "quote": "package main"}
        self.assertTrue(review.supported({"evidence": [evidence]}, sources))
        for change in ({"line": 0}, {"line": 2}, {"quote": ""}, {"quote": "secret"},
                       {"file": "../secret"}, {"kind": "command"}, {"line": True}):
            with self.subTest(change=change):
                self.assertFalse(review.supported({"evidence": [dict(evidence, **change)]}, sources))
        self.assertFalse(review.supported({}, sources))


if __name__ == "__main__":
    unittest.main()
