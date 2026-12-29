# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.

"""Exercise provenance decisions against real Git objects in isolated repositories.

The fixture pins a genuine ancestor as upstream and removes its source in a fork.
Each test then adds a file and invokes the production checker as a subprocess.
Mutable refs and replacement objects are deliberately untrusted inputs.
"""

import os
from pathlib import Path
import subprocess
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("check-licenses.sh").read_text()
ANCHOR = "60990b12d8c5914b9ae0cdfd45632d81d3342342"
MPL = "// SPDX-License-Identifier: MPL-2.0\nmessage Upstream {}\n"
APACHE = "// SPDX-License-Identifier: Apache-2.0\n// Copyright The HeimdallOS Authors.\n"


class LicenseProvenanceTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="heimdall-license-test-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.repo = self.root / "repo"
        self.repo.mkdir()
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
        self.env.update(GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull,
                        GIT_TERMINAL_PROMPT="0")
        self.git("init", "-q")
        self.git("config", "user.name", "License test")
        self.git("config", "user.email", "license-test@example.invalid")
        self.write("upstream.proto", MPL)
        self.write("legacy.proto", "syntax = \"proto3\";\n")
        self.old = self.commit("upstream original")
        self.current = MPL + "// Upstream revision.\n"
        self.write("upstream.proto", self.current)
        self.anchor = self.commit("upstream revision")
        self.git("rm", "upstream.proto", "legacy.proto")
        self.base = self.commit("fork excludes component")
        self.script = self.root / "check-licenses.sh"
        # Pin the fixture's real upstream commit, preserving the production trust
        # model. There is deliberately no caller-controlled production override.
        self.assertEqual(SCRIPT.count("  " + ANCHOR + " #"), 1)
        self.script.write_text(SCRIPT.replace("  " + ANCHOR + " #",
                                              "  " + self.anchor + " #"))

    def git(self, *args):
        return subprocess.check_output(["git", *args], cwd=self.repo,
                                       env=self.env, text=True).strip()

    def write(self, path, text):
        (self.repo / path).write_text(text)

    def commit(self, subject):
        self.git("add", "-A")
        self.git("commit", "-q", "-s", "-m", subject)
        return self.git("rev-parse", "HEAD")

    def check(self, success):
        result = subprocess.run(["bash", str(self.script), self.base, "HEAD"],
                                cwd=self.repo, env=self.env, text=True,
                                capture_output=True, check=False)
        output = result.stdout + result.stderr
        self.assertEqual(result.returncode, 0 if success else 1, output)
        return output

    def test_exact_restoration_names_upstream_commit(self):
        self.write("upstream.proto", self.current)
        self.commit("restore original bytes")
        self.assertIn("byte-identical upstream file in commit " + self.anchor,
                      self.check(True))

    def test_ancestor_version_names_ancestor_not_deletion_commit(self):
        self.write("upstream.proto", MPL)
        self.commit("restore older upstream version")
        self.assertIn("byte-identical upstream file in commit " + self.old,
                      self.check(True))

    def test_exact_upstream_file_can_have_a_new_path(self):
        self.write("relocated.proto", self.current)
        self.commit("restore at a new path")
        self.assertIn(self.anchor, self.check(True))

    def test_merge_only_ancestor_file_is_verified(self):
        self.git("checkout", "--detach", self.old)
        self.write("left.txt", "left\n")
        left = self.commit("left parent")
        self.git("checkout", "--detach", self.old)
        self.write("right.txt", "right\n")
        self.commit("right parent")
        self.git("merge", "--no-ff", "--no-commit", left)
        content = "// SPDX-License-Identifier: MPL-2.0\n" + "".join(
            f"message MergeOnly{i} {{}}\n" for i in range(100))
        self.write("merged.proto", content)
        merged = self.commit("merge introduces upstream file")
        self.git("rm", "merged.proto")
        anchor = self.commit("upstream removes merge file")
        self.base = anchor
        self.script.write_text(self.script.read_text().replace(self.anchor, anchor))
        self.write("merged.proto", content)
        self.commit("restore merge-only upstream bytes")
        self.assertIn("byte-identical upstream file in commit " + merged,
                      self.check(True))

    def release_tag(self, sign):
        """Upstream release line from the old commit with one new MPL file."""
        self.git("checkout", "-q", "--detach", self.old)
        self.write("release.proto", MPL + "// Added on the release line.\n")
        self.git("add", "-A")
        args = ["commit", "-q", "-m", "upstream release commit"]
        if sign:
            args.insert(2, "-s")
        self.git(*args)
        tag = self.git("rev-parse", "HEAD")
        self.git("checkout", "-q", "-")
        return tag

    def test_merged_release_tag_brings_unsigned_upstream_files(self):
        tag = self.release_tag(sign=False)
        second = "  b56a020b643a687ead2080f28d8eceaf88e34185 #"
        self.assertEqual(SCRIPT.count(second), 1)
        self.script.write_text(self.script.read_text().replace(second, "  " + tag + " #"))
        self.git("merge", "-q", "--no-ff", "-m", "merge the release tag", tag)
        output = self.check(True)
        self.assertIn("byte-identical upstream file in commit " + tag, output)

    def test_unreviewed_release_tag_is_not_trusted(self):
        tag = self.release_tag(sign=False)
        self.git("merge", "-q", "--no-ff", "-m", "merge an unreviewed tag", tag)
        output = self.check(False)
        self.assertIn("has no 'Signed-off-by", output)
        self.assertIn("release.proto: added MPL file does not match", output)

    def test_changed_mpl_copy_fails_despite_git_similarity(self):
        self.write("upstream.proto", self.current)
        self.base = self.commit("restore existing upstream source")
        self.write("copy.proto", self.current + "// Local code.\n")
        self.commit("copy and change inherited source")
        status = self.git("diff", "--name-status", "-C", "--find-copies-harder",
                          self.base, "HEAD")
        self.assertTrue(status.startswith("C"), status)
        self.assertIn("does not match verified upstream history", self.check(False))

    def test_exact_mpl_copy_names_verified_commit(self):
        self.write("upstream.proto", self.current)
        self.base = self.commit("restore existing upstream source")
        self.write("copy.proto", self.current)
        self.commit("copy exact upstream source")
        self.assertIn("byte-identical upstream file in commit " + self.anchor,
                      self.check(True))

    def test_modified_restoration_fails(self):
        self.write("upstream.proto", self.current + "message LocalAddition {}\n")
        self.commit("alter inherited bytes during restoration")
        self.assertIn("does not match verified upstream history", self.check(False))

    def test_unrelated_added_mpl_code_fails(self):
        self.write("unrelated.proto", "// SPDX-License-Identifier: MPL-2.0\nmessage Unrelated {}\n")
        self.commit("add unrelated MPL code")
        self.assertIn("does not match verified upstream history", self.check(False))

    def test_mutable_upstream_ref_cannot_authorize_new_code(self):
        self.write("forged.proto", "// SPDX-License-Identifier: MPL-2.0\nmessage Forged {}\n")
        forged = self.commit("local code claiming upstream origin")
        self.git("update-ref", "refs/remotes/upstream/main", forged)
        self.check(False)

    def test_missing_anchor_fails_closed_for_mpl(self):
        self.script.write_text(self.script.read_text().replace(self.anchor, "f" * 40))
        self.write("upstream.proto", self.current)
        self.commit("restore without provenance")
        self.check(False)

    def test_apache_addition_does_not_need_upstream_objects(self):
        self.script.write_text(self.script.read_text().replace(self.anchor, "f" * 40))
        self.write("new.proto", APACHE + "message New {}\n")
        self.commit("add new Apache code")
        self.check(True)

    def test_mixed_notices_fail(self):
        self.write("mixed.proto", APACHE + MPL)
        self.commit("add ambiguous license")
        self.assertIn("cannot carry both", self.check(False))

    def test_replace_ref_cannot_forge_upstream_tree(self):
        self.write("forged.proto", "// SPDX-License-Identifier: MPL-2.0\nmessage Forged {}\n")
        forged = self.commit("forged upstream tree")
        self.git("replace", self.anchor, forged)
        self.check(False)

    def test_headerless_upstream_schema_keeps_exact_bytes(self):
        self.write("legacy.proto", 'syntax = "proto3";\n')
        self.commit("restore schema without inventing a header")
        self.assertIn(self.anchor, self.check(True))

    def test_unrelated_headerless_source_fails(self):
        self.write("unlicensed.proto", "message Unlicensed {}\n")
        self.commit("add new source without license")
        self.assertIn("new files must carry", self.check(False))

    def test_symlink_is_not_a_source_restoration(self):
        (self.repo / "link.proto").symlink_to(self.current)
        self.commit("add symlink with matching blob bytes")
        self.check(False)

    def test_existing_mpl_notice_still_cannot_be_removed(self):
        self.write("upstream.proto", self.current)
        self.base = self.commit("restore upstream source")
        self.write("upstream.proto", "message Upstream {}\n")
        self.commit("strip inherited license")
        self.assertIn("keeps its notice", self.check(False))


if __name__ == "__main__":
    unittest.main()
