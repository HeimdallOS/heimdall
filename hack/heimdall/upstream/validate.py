#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Dispatch candidate validation serially, yielding runner queues to releases."""
import json
import subprocess
import time

REPOSITORY = 'HeimdallOS/heimdall'


def gh(*args):
    return subprocess.run(['gh', *args], check=True, text=True,
                          capture_output=True).stdout.strip()


def runs(**filters):
    args = ['run', 'list', '-R', REPOSITORY, '--limit', '100', '--json',
            'databaseId,status,conclusion,headSha,url,workflowName']
    for key, value in filters.items():
        args.extend(['--' + key, value])
    return json.loads(gh(*args))


def release_waiting():
    return any(row['status'] in ('queued', 'pending', 'waiting', 'requested')
               for row in runs(workflow='heimdall-release.yaml'))


def check(workflow, branch, sha):
    previous = runs(workflow=workflow, branch=branch)
    passed = [r for r in previous if r['headSha'] == sha and r['conclusion'] == 'success']
    if passed:
        return passed[0]
    if release_waiting():
        return {'workflow': workflow, 'conclusion': 'deferred', 'reason': 'Release job waiting'}
    active = [r for r in previous if r['headSha'] == sha and r['status'] != 'completed']
    before = {r['databaseId'] for r in previous}
    if not active:
        gh('workflow', 'run', workflow, '-R', REPOSITORY, '--ref', branch)
    deadline = time.monotonic() + 150 * 60
    while time.monotonic() < deadline:
        candidates = active or [r for r in runs(workflow=workflow, branch=branch)
                                if r['databaseId'] not in before and r['headSha'] == sha]
        if candidates:
            row = json.loads(gh('run', 'view', str(candidates[0]['databaseId']),
                                '-R', REPOSITORY, '--json',
                                'databaseId,status,conclusion,url,headSha'))
            active = [row]
            if row['status'] == 'completed':
                return row
            if row['status'] in ('queued', 'pending', 'waiting', 'requested') and release_waiting():
                gh('run', 'cancel', str(row['databaseId']), '-R', REPOSITORY)
                row.update(conclusion='deferred', reason='Yielded queued job to release')
                return row
        time.sleep(30)
    if active:
        gh('run', 'cancel', str(active[0]['databaseId']), '-R', REPOSITORY)
    return {'workflow': workflow, 'conclusion': 'timed-out'}


def validate(branch, sha):
    results = []
    for workflow in ('heimdall-build.yaml', 'heimdall-e2e-qemu.yaml'):
        try:
            result = check(workflow, branch, sha)
        except subprocess.CalledProcessError as error:
            result = {'workflow': workflow, 'conclusion': 'not-run', 'reason': error.stderr}
        results.append(result)
        if result['conclusion'] != 'success':
            break
    return results
