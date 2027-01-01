# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Real Git fixtures for patch replay, equivalence and conflict handling."""
from contextlib import redirect_stderr
import io
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import series
import sync


class ReplayTest(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.previous = os.getcwd()
        os.chdir(self.directory.name)
        self.environment = patch.dict(os.environ, {'GIT_CONFIG_GLOBAL': '/dev/null',
                                                   'GIT_CONFIG_NOSYSTEM': '1'})
        self.environment.start()
        series.git('init', '-b', 'main')
        series.git('config', 'user.name', 'Fixture Author')
        series.git('config', 'user.email', 'fixture@example.org')
        self.fork = self.commit('shared', 'base', 'Upstream base')

    def tearDown(self):
        self.environment.stop()
        os.chdir(self.previous)
        self.directory.cleanup()

    def commit(self, path, content, message):
        Path(path).write_text(content + '\n')
        series.git('add', '.')
        series.git('commit', '-s', '-m', message)
        return series.git('rev-parse', 'HEAD')

    def target(self):
        series.git('checkout', '-b', 'upstream', self.fork)

    def test_clean_replay_preserves_author_and_trailers(self):
        sha = self.commit('fix', 'fixed', 'Keep this fix')
        report = series.inventory(self.fork, 'HEAD')
        self.target()
        target = self.commit('other', 'upstream', 'Upstream addition')
        sync.replay('.', report, target, {})
        self.assertTrue(report['complete'])
        self.assertEqual(report['patches'][0]['status'], 'clean')
        self.assertEqual(Path('fix').read_text(), 'fixed\n')
        message = series.git('show', '-s', '--format=%B')
        self.assertIn('(cherry picked from commit ' + sha + ')', message)
        self.assertEqual(message.count('Assisted-by: LLM'), 1)
        self.assertIn('Signed-off-by: Fixture Author', message)
        self.assertEqual(series.git('show', '-s', '--format=%ae'), 'fixture@example.org')

    def test_upstream_equivalent_and_policy_drop(self):
        self.commit('fix', 'fixed', 'Local fix')
        dropped = self.commit('optional', 'optional', 'Optional fix')
        report = series.inventory(self.fork, 'HEAD')
        self.target()
        target = self.commit('fix', 'fixed', 'Upstream fix with a different message')
        sync.replay('.', report, target, {dropped: 'Explicit maintainer decision'})
        self.assertEqual([p['status'] for p in report['patches']],
                         ['dropped-upstream-equivalent', 'dropped-by-policy'])
        self.assertFalse(Path('optional').exists())

    def conflict(self, trial):
        self.commit('shared', 'local', 'Local conflicting patch')
        self.commit('independent', 'ok', 'Independent patch')
        report = series.inventory(self.fork, 'HEAD')
        self.target()
        target = self.commit('shared', 'upstream', 'Upstream conflicting patch')
        sync.replay('.', report, target, {}, trial=trial)
        self.assertFalse(report['complete'])
        self.assertEqual(report['patches'][0]['conflict_files'], ['shared'])
        self.assertEqual(Path('shared').read_text(), 'upstream\n')
        self.assertEqual(series.git('status', '--porcelain'), '')
        return report

    def test_release_stops_after_conflict(self):
        report = self.conflict(False)
        self.assertEqual(report['patches'][1]['status'], 'blocked')

    def test_trial_continues_but_marks_dependency_uncertainty(self):
        report = self.conflict(True)
        self.assertEqual(report['patches'][1]['status'], 'clean-after-omission')
        self.assertEqual(Path('independent').read_text(), 'ok\n')

    def test_stable_tag_sorting_excludes_prereleases_and_peeled_refs(self):
        refs = '\n'.join('abc refs/tags/' + tag for tag in
                         ['v1.15.0-rc.0', 'v1.15.10', 'v1.15.2', 'v1.15.0', 'v1.15.0^{}', 'v1.14.9'])
        self.assertEqual(sync.stable_tags(refs), ['v1.15.0', 'v1.15.2', 'v1.15.10'])

    def test_new_base_survives_normal_merge_into_existing_main(self):
        self.commit('local', 'fix', 'Our fix')
        old_source = series.git('rev-parse', 'HEAD')
        self.target()
        target = self.commit('upstream-file', 'new', 'New stable base')
        series.git('checkout', '-b', 'candidate')
        series.git('cherry-pick', old_source)
        series.git('checkout', 'main')
        series.git('merge', '--no-ff', 'candidate', '-m', 'Integrate new tag')
        self.commit('later', 'later', 'Later local fix')
        report = series.inventory(target, 'HEAD')
        self.assertEqual([p['subject'] for p in report['patches']], ['Our fix', 'Later local fix'])
        self.assertEqual(report['files_touched_count'], 2)
        self.assertEqual(sum(p['file_count'] for p in report['patches']), 2)

    def test_second_parent_merge_resolution_replays_on_next_base(self):
        original = self.commit('local', 'fix', 'Our fix')
        self.target()
        base = self.commit('upstream-file', 'new', 'New stable base')
        series.git('checkout', '-b', 'candidate')
        series.git('cherry-pick', original)
        series.git('checkout', 'main')
        series.git('merge', '--no-ff', '--no-commit', 'candidate')
        self.commit('resolution', 'retained', 'Integrate with a merge adjustment')
        report = series.inventory(base, 'HEAD')
        self.assertEqual(report['patches'][-1]['mainline'], 2)
        series.git('checkout', 'upstream')
        target = self.commit('next-upstream-file', 'next', 'Next stable base')
        sync.replay('.', report, target, {})
        self.assertTrue(report['complete'])
        self.assertEqual([p['status'] for p in report['patches']], ['clean', 'clean'])
        self.assertEqual(Path('local').read_text(), 'fix\n')
        self.assertEqual(Path('resolution').read_text(), 'retained\n')
        self.assertEqual(Path('next-upstream-file').read_text(), 'next\n')

    def test_reverted_upstream_fix_is_not_dropped(self):
        self.commit('fix', 'fixed', 'Local fix')
        report = series.inventory(self.fork, 'HEAD')
        self.target()
        upstream_fix = self.commit('fix', 'fixed', 'Upstream equivalent')
        series.git('revert', '--no-edit', upstream_fix)
        sync.replay('.', report, series.git('rev-parse', 'HEAD'), {})
        self.assertEqual(report['patches'][0]['status'], 'clean')
        self.assertTrue(Path('fix').exists())

    def test_publication_records_new_base_without_changing_main(self):
        self.commit('local', 'fix', 'Our fix')
        source = series.git('rev-parse', 'HEAD')
        report = series.inventory(self.fork, source)
        self.target()
        target = self.commit('upstream-file', 'new', 'Stable base')
        report.update(target_tag='v1.15.0', target_commit=target, trial=False)
        sync.replay('.', report, target, {})
        with tempfile.TemporaryDirectory() as remote:
            series.git('init', '--bare', remote)
            series.git('remote', 'add', 'origin', remote)
            with patch.object(sync, 'ensure_proposal') as proposal:
                sync.publish('.', report, 'heimdall/v1.15.0')
                proposal.assert_called_once()
            self.assertEqual(series.git('rev-parse', 'main'), source)
            base = __import__('json').loads(series.git('show', 'HEAD:hack/heimdall/upstream/base.json'))
            self.assertEqual(base['commit'], target)
            self.assertEqual(base['tag'], 'v1.15.0')
            ledger = Path('hack/heimdall/upstream/state/v1.15.0.json').read_text()
            self.assertIn('SPDX-License-Identifier: Apache-2.0', '\n'.join(ledger.splitlines()[:15]))
            self.assertIn('refs/heads/heimdall/v1.15.0', series.git('ls-remote', 'origin'))

    def test_refused_push_keeps_the_replay_in_a_bundle(self):
        self.commit('local', 'fix', 'Our fix')
        report = series.inventory(self.fork, 'HEAD')
        self.target()
        target = self.commit('upstream-file', 'new', 'Stable base')
        report.update(target_tag='v1.15.0', target_commit=target, trial=False)
        sync.replay('.', report, target, {})
        with tempfile.TemporaryDirectory() as outside:
            remote, clone = Path(outside) / 'remote', Path(outside) / 'clone'
            bundle = Path(outside) / 'upstream-series.bundle'
            series.git('clone', '--bare', '.', str(remote))
            hook = remote / 'hooks/pre-receive'
            hook.parent.mkdir(exist_ok=True)
            hook.write_text('#!/bin/sh\necho "refusing to update workflow" >&2\nexit 1\n')
            hook.chmod(0o755)
            series.git('remote', 'add', 'origin', str(remote))
            with patch.object(sync, 'ensure_proposal') as proposal, \
                 self.assertRaises(SystemExit) as refused:
                sync.publish('.', report, 'heimdall/v1.15.0', bundle)
            proposal.assert_not_called()
            self.assertIn('refusing to update workflow', str(refused.exception))
            self.assertNotIn('heimdall/v1.15.0', series.git('ls-remote', 'origin'))
            candidate = series.git('rev-parse', 'HEAD')

            # the commands from README.md, run by somebody who may push
            hook.unlink()
            series.git('clone', str(remote), str(clone))
            os.chdir(clone)
            series.git('fetch', str(bundle), 'HEAD')
            series.git('push', 'origin', 'FETCH_HEAD:refs/heads/heimdall/v1.15.0')
            self.assertIn(candidate + '\trefs/heads/heimdall/v1.15.0', series.git('ls-remote', 'origin'))

    def test_failed_command_prints_its_error(self):
        printed = io.StringIO()
        with redirect_stderr(printed), self.assertRaises(subprocess.CalledProcessError):
            sync.run('git', 'rev-parse', '--verify', 'no-such-branch')
        self.assertIn('git rev-parse failed: fatal:', printed.getvalue())


class ValidationTest(unittest.TestCase):
    def test_failed_candidate_license_check_prevents_build_dispatch(self):
        report = {'complete': True, 'target_tag': 'v1.15.0', 'target_commit': 'base',
                  'patch_count': 0, 'files_touched_count': 0, 'patches': []}
        with patch.object(sync, 'ensure_proposal', return_value={'state': 'OPEN', 'number': 1}), \
             patch.object(sync, 'git', return_value='abc refs/heads/heimdall/v1.15.0'), \
             patch.object(sync, 'run', return_value=subprocess.CompletedProcess([], 0, '', '')), \
             patch.object(sync, 'candidate_license_check', return_value={'conclusion': 'failure'}), \
             patch.object(sync, 'validate') as validate:
            sync.validate_proposal(report, 'heimdall/v1.15.0')
            validate.assert_not_called()
            self.assertEqual(report['validation'], [{'conclusion': 'failure'}])

    def test_failed_build_prevents_queuing_qemu(self):
        import validate
        with patch.object(validate, 'check', return_value={'conclusion': 'failure'}) as check:
            self.assertEqual(len(validate.validate('heimdall/v1.15.0', 'abc')), 1)
            check.assert_called_once_with('heimdall-build.yaml', 'heimdall/v1.15.0', 'abc')

    def test_release_queue_prevents_dispatch(self):
        import validate
        with patch.object(validate, 'runs', return_value=[]), \
             patch.object(validate, 'release_waiting', return_value=True), \
             patch.object(validate, 'gh') as gh:
            self.assertEqual(validate.check('build', 'branch', 'abc')['conclusion'], 'deferred')
            gh.assert_not_called()


if __name__ == '__main__':
    unittest.main()
