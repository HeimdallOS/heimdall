# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.

import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import series


class SeriesTest(unittest.TestCase):
    def test_merge_delta_includes_resolution_without_duplicate_topic_commit(self):
        with tempfile.TemporaryDirectory() as directory:
            previous = os.getcwd()
            os.chdir(directory)
            try:
                with patch.dict(os.environ, {'GIT_CONFIG_GLOBAL': '/dev/null',
                                             'GIT_CONFIG_NOSYSTEM': '1'}):
                    series.git('init', '-b', 'main')
                    series.git('config', 'user.name', 'Test')
                    series.git('config', 'user.email', 'test@example.org')
                    Path('base').write_text('base\n')
                    series.git('add', '.')
                    series.git('commit', '-m', 'upstream')
                    fork = series.git('rev-parse', 'HEAD')
                    series.git('checkout', '-b', 'feature')
                    Path('feature').write_text('fix\n')
                    series.git('add', '.')
                    series.git('commit', '-m', 'fix: explain why')
                    series.git('checkout', 'main')
                    series.git('merge', '--no-ff', 'feature', '-m', 'Keep the fix')
                    report = series.inventory(fork, 'HEAD')
                    self.assertEqual(report['patch_count'], 1)
                    self.assertEqual(report['files_touched'], ['feature'])
                    self.assertEqual(report['patches'][0]['mainline'], 1)
                    self.assertIn('Keep the fix', report['patches'][0]['reason'])
                    self.assertEqual(series.inventory('feature', 'HEAD')['patch_count'], 0)
            finally:
                os.chdir(previous)


if __name__ == '__main__':
    unittest.main()
