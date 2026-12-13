# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location("select_round", Path(__file__).with_name("select-round.py"))
planner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(planner)
REPO = "HeimdallOS/heimdall"


class RoundTests(unittest.TestCase):
    def test_nightly_is_deterministic_and_weekly_has_only_newest_line(self):
        self.assertEqual(planner.select("schedule", {"schedule":"17 1 * * *"}, [], REPO),
                         (["v1.15", "v1.14"], False, ""))
        self.assertEqual(planner.select("schedule", {"schedule":"17 3 * * 0"}, [], REPO),
                         (["v1.15"], True, ""))

    def test_completed_release_finds_published_candidate_but_ignores_drafts_and_other_runs(self):
        run = {"conclusion":"success", "head_repository":{"full_name":REPO},
               "run_started_at":"2026-12-13T01:00:00Z", "updated_at":"2026-12-13T02:00:00Z"}
        release = {"tag_name":"v1.15.0-heimdall.2", "prerelease":True, "draft":False,
                   "published_at":"2026-12-13T01:30:00Z"}
        self.assertEqual(planner.select("workflow_run", {"workflow_run":run}, [release], REPO),
                         (["v1.15"], True, release["tag_name"]))
        for changes in ({"draft":True}, {"prerelease":False}, {"published_at":"2026-12-12T01:30:00Z"}):
            self.assertEqual(planner.select("workflow_run", {"workflow_run":run}, [dict(release, **changes)], REPO),
                             ([], False, ""))
        run["head_repository"]["full_name"] = "fork/heimdall"
        self.assertEqual(planner.select("workflow_run", {"workflow_run":run}, [release], REPO), ([], False, ""))

    def test_published_prerelease_uses_its_image_tag(self):
        release = {"tag_name":"v1.15.0-rc.2", "prerelease":True, "draft":False}
        self.assertEqual(planner.select("release", {"release":release}, [], REPO),
                         (["v1.15"], True, release["tag_name"]))


if __name__ == "__main__":
    unittest.main()
