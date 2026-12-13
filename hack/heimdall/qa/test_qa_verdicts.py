# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Tests for qa_verdicts.py. Run: python3 -m unittest discover hack/heimdall/qa"""

import unittest

import qa_verdicts as qa


def comment(body, author="tester", created="2026-12-11T10:00:00Z"):
    return {"body": body, "user": {"login": author}, "created_at": created, "html_url": "https://example.invalid/c"}


class VerdictsTest(unittest.TestCase):
    def test_finds_verdicts_oldest_first(self):
        found = qa.verdicts([
            comment("### QA Result: pass\nInstalled from the ISO.", created="2026-12-11T12:00:00Z"),
            comment("Looks good to me"),
            comment("Retested.\n\n### QA Result: FAIL\nThe node did not boot.", author="other", created="2026-12-11T11:00:00Z"),
        ])
        self.assertEqual([v["verdict"] for v in found], ["FAIL", "PASS"])
        self.assertEqual(found[0]["author"], "other")

    def test_mention_in_prose_is_not_a_verdict(self):
        self.assertEqual(qa.verdicts([comment("Please post a ### QA Result: PASS comment")]), [])

    def test_latest_wins(self):
        found = qa.verdicts([
            comment("### QA Result: PASS", created="2026-12-11T10:00:00Z"),
            comment("### QA Result: BLOCKED", created="2026-12-12T10:00:00Z"),
        ])
        conclusion, title, report = qa.summary(found)
        self.assertEqual((conclusion, title), ("neutral", "QA: BLOCKED"))
        self.assertIn("| PASS | @tester |", report)

    def test_pass_succeeds_and_nothing_is_neutral(self):
        self.assertEqual(qa.summary(qa.verdicts([comment("### QA Result: PASS")]))[0], "success")
        self.assertEqual(qa.summary([])[0], "neutral")


if __name__ == "__main__":
    unittest.main()
