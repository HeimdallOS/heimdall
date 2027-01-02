# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Tests for pick_edge_commit.py. Run: python3 -m unittest discover hack/heimdall/edge"""

import unittest

import pick_edge_commit as pick


def run(name, conclusion="success", status="completed"):
    return {"name": name, "status": status, "conclusion": conclusion}


class VerdictTest(unittest.TestCase):
    def test_green_with_e2e(self):
        self.assertEqual(pick.verdict([run("check"), run("e2e-qemu"), run("lint", "skipped")])[0], True)

    def test_needs_e2e(self):
        self.assertEqual(pick.verdict([run("check"), run("e2e-qemu", "skipped")]), (False, "no successful e2e-qemu run"))

    def test_failed_check(self):
        self.assertEqual(pick.verdict([run("check", "failure"), run("e2e-qemu")]), (False, "checks failed: check"))

    def test_running_check(self):
        ok, reason = pick.verdict([run("e2e-qemu"), run("scan", None, "in_progress")])
        self.assertFalse(ok)
        self.assertIn("scan", reason)

    def test_informational_checks_do_not_count(self):
        runs = [run("e2e-qemu"), run("conventional-commit", "failure"), run("QA verdicts", "neutral")]
        self.assertEqual(pick.verdict(runs)[0], True)

    def test_full_run_neither_blocks_nor_replaces_the_short_one(self):
        full_run = run("e2e-full / e2e-qemu", "failure")
        self.assertEqual(pick.verdict([run("e2e-qemu"), full_run])[0], True)
        self.assertEqual(pick.verdict([run("e2e-full / e2e-qemu")]), (False, "no successful e2e-qemu run"))


if __name__ == "__main__":
    unittest.main()
