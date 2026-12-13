# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Exercise the real packaging step, replacing only external tool installation/signing."""
import hashlib
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
import yaml

ROOT = Path(__file__).resolve().parents[2]


class ReleaseArchiveTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        tools = self.root / 'hack/heimdall'
        tools.mkdir(parents=True)
        (tools / 'install-ci-tools.sh').write_text('#!/bin/sh\nexit 0\n')
        (tools / 'retry.sh').write_text('#!/bin/sh\nprintf "%s\\n" "$*" >> "$GITHUB_WORKSPACE/signing-calls"\n')
        for tool in tools.iterdir():
            tool.chmod(0o755)
        (self.root / 'release-files').mkdir()
        (self.root / 'conformance-results').mkdir()
        (self.root / 'release-files/sha256sum.txt').write_text('existing checksum\n')
        (self.root / 'release-files/sha512sum.txt').write_text('existing checksum\n')
        (self.root / 'conformance-results/e2e.log').write_text('recorded output\n')
        (self.root / 'conformance-results/junit_01.xml').write_text('<testsuite/>\n')
        workflow = yaml.safe_load((ROOT / '.github/workflows/heimdall-release.yaml').read_text())
        self.script = next(step['run'] for step in workflow['jobs']['release']['steps']
                           if step['name'] == 'package and sign conformance test logs')

    def package(self):
        return subprocess.run(['bash', '-e', '-o', 'pipefail', '-c', self.script], cwd=self.root,
                              env={**os.environ, 'VERSION': 'v-test', 'GITHUB_WORKSPACE': str(self.root),
                                   'RUNNER_TEMP': str(self.root / 'tmp')}, capture_output=True, text=True, check=False)

    def test_archive_is_in_both_signed_checksum_lists(self):
        result = self.package()
        self.assertEqual(result.returncode, 0, result.stderr)
        name = 'heimdallos-conformance-v-test.tar.gz'
        archive = self.root / 'release-files' / name
        with tarfile.open(archive) as files:
            self.assertEqual(files.extractfile('./e2e.log').read(), b'recorded output\n')
            self.assertIsNotNone(files.extractfile('./junit_01.xml'))
        for algorithm in ('sha256', 'sha512'):
            checksums = (self.root / f'release-files/{algorithm}sum.txt').read_text()
            self.assertTrue(checksums.startswith('existing checksum\n'))
            self.assertIn(f'{hashlib.new(algorithm, archive.read_bytes()).hexdigest()}  {name}', checksums)
        calls = (self.root / 'signing-calls').read_text().splitlines()
        self.assertEqual(len(calls), 3)
        for file in (name, 'sha256sum.txt', 'sha512sum.txt'):
            self.assertTrue(any(line.endswith(f'--bundle {file}.bundle {file}') for line in calls))

    def test_empty_log_prevents_packaging_and_signing(self):
        (self.root / 'conformance-results/e2e.log').write_text('')
        self.assertNotEqual(self.package().returncode, 0)
        self.assertFalse((self.root / 'signing-calls').exists())
        self.assertFalse(list((self.root / 'release-files').glob('*.tar.gz')))
