# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Exercise real Git histories and the PR-policy failure path."""

import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import sync


class GitHistory(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.cwd = self.temp.name
        sync.git("init", "-b", "main", cwd=self.cwd)
        sync.git("config", "user.name", "Fork maintainer", cwd=self.cwd)
        sync.git("config", "user.email", "maintainer@example.org", cwd=self.cwd)
        self.commit("base", "base\n")
        self.fork = sync.git("rev-parse", "HEAD", cwd=self.cwd)
        self.policy = {"commits": {}, "paths": [
            {"pattern": ".github/*", "reason": "own infrastructure"}]}

    def commit(self, path, text):
        target = Path(self.cwd, path)
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(text)
        sync.git("add", path, cwd=self.cwd)
        sync.git("commit", "-s", "-m", f"change {path}", cwd=self.cwd)
        return sync.git("rev-parse", "HEAD", cwd=self.cwd)

    def test_equivalent_patch_with_different_commit_is_already_present(self):
        upstream = self.commit("fix", "fixed\n")
        sync.git("checkout", "-b", "fork", self.fork, cwd=self.cwd)
        self.commit("unrelated", "fork\n")
        local = self.commit("fix", "fixed\n")
        self.assertNotEqual(upstream, local)
        status, _ = sync.classify(upstream, ["fix"], set(), {sync.patch_id(local, self.cwd)},
                                  set(), self.policy, self.cwd)
        self.assertEqual(status, "already-present")

    def test_trailer_deduplication_does_not_depend_on_patch(self):
        sha = self.commit("fix", "fix\n")
        status, _ = sync.classify(sha, ["fix"], {sha}, set(), set(), self.policy, self.cwd)
        self.assertEqual(status, "already-present")

    def test_fork_overlap_is_conflict_even_when_patch_can_apply(self):
        sha = self.commit("base", "base\nmore\n")
        status, reason = sync.classify(sha, ["base"], set(), set(), {"base"}, self.policy, self.cwd)
        self.assertEqual(status, "conflict")
        self.assertIn("base", reason)

    def test_clean_commit_is_selected(self):
        sha = self.commit("fix", "fix\n")
        status, _ = sync.classify(sha, ["fix"], set(), set(), {"base"}, self.policy, self.cwd)
        self.assertEqual(status, "clean")

    def test_mixed_policy_commit_is_not_silently_skipped(self):
        self.assertEqual(sync.skip_reason("x", [".github/ci.yaml"], self.policy), "own infrastructure")
        self.assertIsNone(sync.skip_reason("x", [".github/ci.yaml", "go.mod"], self.policy))
        sha = self.commit("fix", "fix\n")
        status, _ = sync.classify(sha, [".github/ci.yaml", "go.mod"], set(), set(), set(), self.policy, self.cwd)
        self.assertEqual(status, "conflict")

    def test_signed_pick_preserves_author_and_provenance(self):
        sync.git("config", "user.name", "Upstream author", cwd=self.cwd)
        sync.git("config", "user.email", "upstream@example.org", cwd=self.cwd)
        sha = self.commit("fix", "fix\n")
        sync.git("checkout", "-b", "fork", self.fork, cwd=self.cwd)
        sync.git("config", "user.name", "Fork maintainer", cwd=self.cwd)
        sync.git("config", "user.email", "maintainer@example.org", cwd=self.cwd)
        self.assertIsNone(sync.pick(sha, self.cwd))
        self.assertEqual(sync.git("show", "-s", "--format=%ae", cwd=self.cwd), "upstream@example.org")
        message = sync.git("show", "-s", "--format=%B", cwd=self.cwd)
        self.assertIn(f"(cherry picked from commit {sha})", message)
        self.assertIn("Signed-off-by: Upstream author <upstream@example.org>", message)
        self.assertIn("Signed-off-by: Fork maintainer <maintainer@example.org>", message)
        self.assertEqual(message.count("Assisted-by: LLM"), 1)

    def test_conflict_aborts_without_leaving_markers(self):
        sha = self.commit("base", "upstream\n")
        sync.git("checkout", "-b", "fork", self.fork, cwd=self.cwd)
        self.commit("base", "fork\n")
        error = sync.pick(sha, self.cwd)
        self.assertIn("base", error)
        self.assertEqual(Path(self.cwd, "base").read_text(), "fork\n")
        self.assertEqual(sync.git("status", "--porcelain", cwd=self.cwd), "")

    def test_ledger_reads_pending_and_merged_proposals(self):
        path = f"{sync.STATE}/batch.json"
        sha = self.commit(path, json.dumps({"commits": [{"sha": "pending"}]}))
        sync.git("update-ref", "refs/remotes/origin/upstream-sync/test", sha, cwd=self.cwd)
        sync.git("checkout", "--detach", self.fork, cwd=self.cwd)
        original = sync.git
        with patch.object(sync, "git", side_effect=lambda *a, **k: original(*a, cwd=self.cwd, **k)):
            self.assertEqual(sync.proposed_commits("HEAD"), {"pending"})


    def test_patch_tags_form_distinct_batches(self):
        first = self.commit("one", "one\n")
        sync.git("tag", "upstream/v1.15.1", cwd=self.cwd)
        second = self.commit("two", "two\n")
        sync.git("tag", "upstream/v1.15.2", cwd=self.cwd)
        original_command = sync.command
        def run(*args, **kwargs):
            kwargs["cwd"] = kwargs.get("cwd") or self.cwd
            return original_command(*args, **kwargs)
        with patch.object(sync, "command", side_effect=run):
            groups = sync.batches("release-1.15", self.fork, [{"sha": first}, {"sha": second}])
        self.assertEqual(groups, [("v1.15.1", [{"sha": first}]), ("v1.15.2", [{"sha": second}])])

    def test_pending_branch_can_retry_failed_pr_creation(self):
        batch, lane = "v1.15.1", "clean"
        row = dict(sha="upstream", status="applied", subject="fix", reason="picked", files=[])
        sha = self.commit(f"{sync.STATE}/{batch}-{lane}.json", json.dumps({"commits": [row]}))
        sync.git("update-ref", f"refs/remotes/origin/upstream-sync/{batch}-{lane}", sha, cwd=self.cwd)
        original_command = sync.command
        def run(*args, **kwargs):
            kwargs["cwd"] = kwargs.get("cwd") or self.cwd
            return original_command(*args, **kwargs)
        with patch.object(sync, "command", side_effect=run), patch.object(sync, "publish", return_value="PR") as publish:
            self.assertEqual(sync.propose("HeimdallOS/heimdall", "main", batch,
                             [dict(row, status="already-proposed")], lane, self.policy), "PR")
        self.assertIn("**applied**", publish.call_args.args[4])


    def test_unexpected_conflict_moves_to_separate_draft(self):
        remote = Path(self.temp.name, "remote.git")
        sync.git("init", "--bare", str(remote), cwd=self.cwd)
        sync.git("remote", "add", "origin", str(remote), cwd=self.cwd)
        sync.git("update-ref", "refs/remotes/origin/main", self.fork, cwd=self.cwd)
        row = dict(sha=self.fork, status="clean", subject="fix", reason="no overlap", files=["base"])
        original_command = sync.command
        def run(*args, **kwargs):
            kwargs["cwd"] = kwargs.get("cwd") or self.cwd
            return original_command(*args, **kwargs)
        with patch.object(sync, "command", side_effect=run), patch.object(sync, "pick", return_value="conflict in base"), patch.object(sync, "publish", return_value="draft") as publish:
            self.assertIsNone(sync.propose("HeimdallOS/heimdall", "main", "batch", [row], "clean", self.policy))
            self.assertEqual(row["status"], "conflict")
            self.assertEqual(sync.propose("HeimdallOS/heimdall", "main", "batch", [row], "conflict", self.policy), "draft")
        self.assertTrue(publish.call_args.args[5])
        self.assertIn("**unresolved**", publish.call_args.args[4])
        refs = sync.git("--git-dir", str(remote), "for-each-ref", "--format=%(refname)", cwd=self.cwd)
        self.assertEqual(refs, "refs/heads/upstream-sync/batch-conflict")

    def test_policy_matches_removed_hypervisor_paths(self):
        policy = sync.read_json_yaml(Path(sync.__file__).with_name("skip.yaml"))
        for path in ["internal/app/hypervisord/service.go",
                     "internal/app/machined/pkg/controllers/hypervisor/vm.go"]:
            with self.subTest(path=path):
                self.assertIn("ROADMAP", sync.skip_reason("x", [path], policy))


class Publishing(unittest.TestCase):
    def test_policy_denial_creates_issue_with_compare_and_body(self):
        denied = subprocess.CalledProcessError(1, "gh", stderr="GitHub Actions is not permitted to create pull requests")
        with patch.object(sync, "api", side_effect=[[], denied, [], {"html_url": "issue"}]) as api:
            self.assertEqual(sync.publish("HeimdallOS/heimdall", "upstream-sync/test", "main", "title", "commit list", True), "issue")
        body = api.call_args.args[2]["body"]
        self.assertIn("compare/main...upstream-sync/test", body)
        self.assertIn("commit list", body)
        self.assertIn("Allow GitHub Actions", body)

    def test_closed_pr_is_not_recreated(self):
        with patch.object(sync, "api", return_value=[{"html_url": "closed"}]) as api:
            self.assertEqual(sync.publish("HeimdallOS/heimdall", "branch", "main", "title", "body", False), "closed")
        api.assert_called_once()

    def test_other_api_errors_fail_the_job(self):
        error = subprocess.CalledProcessError(1, "gh", stderr="HTTP 500")
        with patch.object(sync, "api", side_effect=[[], error]):
            with self.assertRaises(subprocess.CalledProcessError):
                sync.publish("HeimdallOS/heimdall", "branch", "main", "title", "body", False)


if __name__ == "__main__":
    unittest.main()
