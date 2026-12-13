# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Tests for the rules of heimdall_bot.py. Run: python3 -m unittest discover hack/heimdall/bot"""

import unittest

import heimdall_bot as bot

BUG_TEMPLATE = (bot.TEMPLATE_DIR / "BUG_REPORT.md").read_text()
TEMPLATE = bot.template_lines()


def own(body):
    return bot.reporter_text(body, TEMPLATE)


class AreasTest(unittest.TestCase):
    def test_picks_matching_areas_best_first(self):
        text = "Bond interface loses its VLAN after upgrade\nThe bond and the vlan are gone after talosctl upgrade."
        self.assertEqual(bot.areas_for(text), ["area/network", "area/install-upgrade", "area/cli"])

    def test_no_keywords_no_labels(self):
        self.assertEqual(bot.areas_for("Something odd happens sometimes"), [])

    def test_word_boundaries(self):
        # "isolated" must not select area/install-upgrade through "iso".
        self.assertNotIn("area/install-upgrade", bot.areas_for("isolated tenants"))

    def test_template_text_selects_nothing(self):
        self.assertEqual(bot.areas_for(own(BUG_TEMPLATE)), [])


class MissingInfoTest(unittest.TestCase):
    def test_untouched_template_lacks_everything(self):
        self.assertTrue(bot.is_bug_report([], BUG_TEMPLATE))
        self.assertEqual(bot.missing_bug_info(own(BUG_TEMPLATE)), ["version", "config", "logs"])

    def test_complete_report(self):
        body = BUG_TEMPLATE + (
            "\nNodes run v1.15.0-heimdall.1.\n"
            "```yaml\nmachine:\n  network:\n    hostname: n1\n```\n"
            "```\n[  12.1] link eth0 down\n[  12.2] link eth0 up\n[  12.3] dhcp timeout\n```\n"
        )
        self.assertEqual(bot.missing_bug_info(own(body)), [])

    def test_attachment_counts_as_logs(self):
        body = "v1.15.0 here\nkind: LinkConfig\nhttps://github.com/user-attachments/files/123/support.zip"
        self.assertEqual(bot.missing_bug_info(body), [])

    def test_config_block_is_not_logs(self):
        body = "v1.15.0\n```yaml\napiVersion: v1alpha1\nkind: DummyLinkConfig\nname: d1\n```"
        self.assertEqual(bot.missing_bug_info(body), ["logs"])

    def test_feature_request_is_not_a_bug(self):
        self.assertFalse(bot.is_bug_report(["enhancement"], "## Feature Request\n"))


class SimilarTitlesTest(unittest.TestCase):
    def test_reworded_titles(self):
        self.assertTrue(bot.titles_similar("Node hangs on reboot with NFS mount", "Reboot hangs when NFS mount is stuck on the node"))

    def test_typo(self):
        self.assertTrue(bot.titles_similar("kubespan peers flapping", "kubespan peer flapping"))

    def test_different_problems(self):
        self.assertFalse(bot.titles_similar("etcd snapshot fails on arm64", "Bond interface loses VLAN after upgrade"))

    def test_one_shared_word_is_not_enough(self):
        self.assertFalse(bot.titles_similar("upgrade docs", "upgrade breaks kubelet certificates"))


class CommentsTest(unittest.TestCase):
    def test_every_comment_has_marker_and_footer(self):
        url = "https://github.com/HeimdallOS/heimdall/actions/runs/1"
        for comment, marker in [
            (bot.missing_info_comment(["logs"], url), bot.MARK_MISSING_INFO),
            (bot.duplicates_comment([{"number": 3, "title": "t", "state": "OPEN"}], url), bot.MARK_DUPLICATES),
            (bot.stale_comment(30, url), bot.MARK_STALE),
        ]:
            self.assertTrue(comment.startswith(marker))
            self.assertIn("Posted by the HeimdallOS bot", comment)
            self.assertIn(url, comment)


if __name__ == "__main__":
    unittest.main()
