#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Inventory the fork's first-parent patch series without changing Git history."""

import argparse
import json
import subprocess
import sys
from pathlib import Path


def run(*args, cwd=None, check=True):
    result = subprocess.run(args, cwd=cwd, capture_output=True, text=True)
    if check and result.returncode:
        # CalledProcessError names the command and its exit code only, so print
        # what the command said before the traceback ends the run.
        print(f"{' '.join(args[:2])} failed: {result.stderr.strip()}", file=sys.stderr)
        result.check_returncode()
    return result


def git(*args):
    return run('git', *args).stdout.strip()


def inventory(fork, source):
    fork = git('rev-parse', '--verify', f'{fork}^{{commit}}')
    source = git('rev-parse', '--verify', f'{source}^{{commit}}')
    # First-parent deltas retain merge resolutions and avoid counting the same
    # feature once on its topic branch and again at the integration merge.
    chain = []
    cursor = source
    while cursor != fork:
        parents = git('show', '-s', '--format=%P', cursor).split()
        selected = None
        for number, parent in enumerate(parents, 1):
            if subprocess.run(['git', 'merge-base', '--is-ancestor', fork, parent],
                              capture_output=True).returncode == 0:
                selected = (cursor, parent, number if len(parents) > 1 else None)
                break
        if selected is None:
            raise ValueError('The versioned base must be an ancestor of the source')
        chain.append(selected)
        cursor = selected[1]
    patches = []
    touched = set()
    for sha, parent, mainline in reversed(chain):
        paths = git('diff', '--name-only', '--no-renames', parent, sha).splitlines()
        if not paths:
            continue
        subject = git('show', '-s', '--format=%s', sha)
        body = git('show', '-s', '--format=%B', sha)
        patches.append({'commit': sha, 'subject': subject, 'reason': body,
                        'reason_source': 'commit message; requires maintainer review',
                        'files': paths, 'file_count': len(paths), 'parent': parent, 'mainline': mainline})
        touched.update(paths)
    return {'source': source, 'fork_point': fork, 'patch_count': len(patches),
            'files_touched_count': len(touched), 'files_touched': sorted(touched),
            'patches': patches, 'cost_order': [p['commit'] for p in sorted(patches, key=lambda p: (-p['file_count'], p['commit']))]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--fork-point', required=True)
    parser.add_argument('--source', default='origin/main')
    parser.add_argument('--output', default='patch-series.json')
    args = parser.parse_args()
    result = inventory(args.fork_point, args.source)
    Path(args.output).write_text(json.dumps(result, indent=2) + '\n')
    print(f"{result['patch_count']} patches; {result['files_touched_count']} files touched")


if __name__ == '__main__':
    main()
