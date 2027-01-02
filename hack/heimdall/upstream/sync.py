#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Replay HeimdallOS patches onto an explicitly selected upstream release tag."""

import argparse
import json
import re
import subprocess
import tempfile
from pathlib import Path

from series import git, inventory, run
from validate import validate

UPSTREAM = 'https://github.com/siderolabs/talos.git'
ROOT = Path(__file__).resolve().parent
POLICY = ROOT / 'skip.yaml'
BASE = ROOT / 'base.json'


def patch_id(parent, commit, cwd=None):
    diff = run('git', 'diff', '--binary', parent, commit, cwd=cwd).stdout
    result = subprocess.run(['git', 'patch-id', '--stable'], input=diff,
                            text=True, capture_output=True, check=True, cwd=cwd)
    return result.stdout.split()[0] if result.stdout.strip() else None


def upstream_patches(fork, target):
    common = git('merge-base', fork, target)
    result = set()
    for sha in git('rev-list', '--no-merges', f'{common}..{target}').splitlines():
        identity = patch_id(f'{sha}^', sha)
        if identity:
            result.add(identity)
    return result


def present_in_tree(row, directory):
    # History can contain a fix followed by its revert. Require evidence in
    # the candidate tree as well before declaring a local patch unnecessary.
    diff = run('git', 'diff', '--binary', row['parent'], row['commit']).stdout
    return subprocess.run(['git', 'apply', '--reverse', '--check'], input=diff,
                          text=True, capture_output=True, cwd=directory).returncode == 0


def replay(directory, report, target, skips, trial=False):
    run('git', 'checkout', '--detach', target, cwd=directory)
    known = upstream_patches(report['fork_point'], target)
    blocked = False
    for row in report['patches']:
        sha = row['commit']
        if sha in skips:
            row.update(status='dropped-by-policy', detail=skips[sha])
            continue
        identity = patch_id(row['parent'], sha)
        if identity and identity in known and present_in_tree(row, directory):
            row.update(status='dropped-upstream-equivalent', detail='Identical stable patch ID in upstream tag history')
            continue
        if blocked and not trial:
            row.update(status='blocked', detail='Resolve the preceding conflict before replaying this patch')
            continue
        args = ['git', 'cherry-pick', '-x', '--signoff']
        if row['mainline']:
            args.extend(['-m', str(row['mainline'])])
        result = run(*args, sha, cwd=directory, check=False)
        if result.returncode:
            files = run('git', 'diff', '--name-only', '--diff-filter=U', cwd=directory).stdout.splitlines()
            # An empty pick is not enough evidence of an upstream fix. Keep it
            # for review rather than silently discarding a potentially lost fix.
            run('git', 'cherry-pick', '--abort', cwd=directory)
            row.update(status='needs-changes', detail=result.stderr, conflict_files=files)
            blocked = True
        else:
            message = run('git', 'show', '-s', '--format=%B', 'HEAD', cwd=directory).stdout
            message = '\n'.join(line for line in message.splitlines()
                                if not line.startswith('Assisted-by:'))
            run('git', 'commit', '--amend', '-s', '-m', message.rstrip() + '\n\nAssisted-by: LLM', cwd=directory)
            row.update(status='clean-after-omission' if blocked else 'clean',
                       detail='Applied after omitting a conflict; dependencies need review' if blocked else 'Applied without manual edits',
                       replayed_commit=run('git', 'rev-parse', 'HEAD', cwd=directory).stdout.strip())
    report['complete'] = not blocked


def body(report):
    lines = ['HeimdallOS patch series replay onto ' + report['target_tag'] + '.', '',
             f"{report['patch_count']} patches; {report['files_touched_count']} distinct files touched. File counts overlap across patches.", '',
             'Build, unit and QEMU checks must pass before integration. A draft is an incomplete replay.', '',
             '| Patch | Files | Result | Reason |', '| --- | ---: | --- | --- |']
    for row in sorted(report['patches'], key=lambda p: -p['file_count']):
        title = row['subject'].replace('|', '\\|')
        reason = row['detail'].replace('\n', ' ').replace('|', '\\|')
        lines.append(f"| [{title}](https://github.com/HeimdallOS/heimdall/commit/{row['commit']}) | {row['file_count']} | {row['status']} | {reason} |")
    if report.get('validation'):
        lines.extend(['', 'Validation:', '```json', json.dumps(report['validation'], indent=2), '```'])
    return '\n'.join(lines) + '\n'


def publish(directory, report, branch, bundle='upstream-series.bundle'):
    if report['complete']:
        state = json.loads(BASE.read_text())
        state.update(commit=report['target_commit'], tag=report['target_tag'])
        state_path = Path(directory) / 'hack/heimdall/upstream/base.json'
        state_path.parent.mkdir(parents=True, exist_ok=True)
        state_path.write_text(json.dumps(state, indent=2) + '\n')
        run('git', 'add', str(state_path), cwd=directory)
    ledger = Path(directory) / 'hack/heimdall/upstream/state' / (report['target_tag'] + '.json')
    ledger.parent.mkdir(parents=True, exist_ok=True)
    report = {'$comment': 'SPDX-License-Identifier: Apache-2.0; Copyright The HeimdallOS Authors.',
              **report}
    ledger.write_text(json.dumps(report, indent=2) + '\n')
    run('git', 'add', str(ledger), cwd=directory)
    run('git', 'commit', '-s', '-m', 'chore(upstream): record patch replay\n\nAssisted-by: LLM', cwd=directory)
    # A non-forced push makes target-tag branches immutable on retries and
    # refuses to overwrite another publisher's work.
    pushed = run('git', 'push', 'origin', f'HEAD:refs/heads/{branch}', cwd=directory, check=False)
    if pushed.returncode:
        # The worktree is removed on exit, so keep the commits for a maintainer.
        bundle = Path(bundle).resolve()
        run('git', 'bundle', 'create', str(bundle), f"{report['target_commit']}..HEAD", cwd=directory)
        raise SystemExit(f'Cannot push {branch}: {pushed.stderr.strip()}\n'
                         f'The replay is saved in {bundle.name}. README.md says how to push it by hand.')
    ensure_proposal(report, branch)


def ensure_proposal(report, branch):
    existing = json.loads(run('gh', 'pr', 'list', '-R', 'HeimdallOS/heimdall',
                              '--head', branch, '--state', 'all', '--json', 'number,state,isDraft').stdout)
    if existing:
        return existing[0]
    with tempfile.NamedTemporaryFile(mode='w', suffix='.md') as description:
        description.write(body(report))
        description.flush()
        run('gh', 'pr', 'create', '-R', 'HeimdallOS/heimdall', '--base', 'main',
            '--head', branch, '--title', 'chore(upstream): replay patches on ' + report['target_tag'],
            '--body-file', description.name, '--draft')
    return json.loads(run('gh', 'pr', 'list', '-R', 'HeimdallOS/heimdall',
                         '--head', branch, '--json', 'number,state,isDraft').stdout)[0]


def candidate_license_check(sha, base):
    with tempfile.TemporaryDirectory(prefix='heimdall-candidate-check-') as directory:
        git('worktree', 'add', '--detach', directory, sha)
        try:
            result = run('bash', str(ROOT.parent / 'check-licenses.sh'), base, 'HEAD',
                         cwd=directory, check=False)
            return {'workflow': 'DCO and licenses',
                    'conclusion': 'success' if result.returncode == 0 else 'failure',
                    'reason': result.stdout + result.stderr}
        finally:
            git('worktree', 'remove', '--force', directory)


def validate_proposal(report, branch):
    proposal = ensure_proposal(report, branch)
    if proposal['state'] != 'OPEN' or not report['complete']:
        return
    run('gh', 'pr', 'edit', str(proposal['number']), '-R', 'HeimdallOS/heimdall',
        '--add-label', 'e2e-qemu')
    sha = git('ls-remote', 'origin', 'refs/heads/' + branch).split()[0]
    report['validation'] = [candidate_license_check(sha, report['target_commit'])]
    if report['validation'][0]['conclusion'] == 'success':
        report['validation'].extend(validate(branch, sha))
    if (proposal.get('isDraft', True) and len(report['validation']) == 3
            and all(r['conclusion'] == 'success' for r in report['validation'])):
        run('gh', 'pr', 'ready', str(proposal['number']), '-R', 'HeimdallOS/heimdall')
    with tempfile.NamedTemporaryFile(mode='w', suffix='.md') as description:
        description.write(body(report))
        description.flush()
        run('gh', 'pr', 'edit', str(proposal['number']), '-R', 'HeimdallOS/heimdall',
            '--body-file', description.name)


def stable_tags(refs):
    tags = {line.split()[1].removeprefix('refs/tags/') for line in refs.splitlines()}
    return sorted((tag for tag in tags if re.fullmatch(r'v1\.15\.\d+', tag)),
                  key=lambda tag: int(tag.rsplit('.', 1)[1]))


def write_report(report, output):
    Path(output).write_text(json.dumps(report, indent=2) + '\n')
    if 'target_tag' in report:
        Path(output).with_suffix('.md').write_text(body(report))
    counts = {}
    for row in report['patches']:
        status = row.get('status', 'inventory')
        counts[status] = counts.get(status, 0) + 1
    print(f"{report['patch_count']} patches; {report['files_touched_count']} distinct files touched")
    print(json.dumps(counts, sort_keys=True))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--branch', choices=['main', 'release-1.15'], default='release-1.15')
    parser.add_argument('--source', default='origin/main')
    parser.add_argument('--dry-run', action='store_true')
    parser.add_argument('--output', default='upstream-series.json')
    args = parser.parse_args()
    state = json.loads(BASE.read_text())
    report = inventory(state['commit'], args.source)
    trial = args.branch == 'main'
    if trial and not args.dry_run:
        parser.error('main trial requires --dry-run; it never publishes branches')
    if trial:
        git('fetch', '--no-tags', UPSTREAM, 'main')
        target = git('rev-parse', 'FETCH_HEAD^{commit}')
        tag = 'main-' + target[:12]
    else:
        tags = stable_tags(git('ls-remote', '--tags', UPSTREAM, 'refs/tags/v1.15.*'))
        if state['tag'] is None and 'v1.15.0' not in tags:
            tags = []
        tags = [tag for tag in tags if state['tag'] is None or
                int(tag.rsplit('.', 1)[1]) > int(state['tag'].rsplit('.', 1)[1])]
        if not tags:
            report['notice'] = 'Waiting for a newer stable v1.15 tag; prereleases are excluded'
            write_report(report, args.output)
            print(report['notice'])
            return
        tag = tags[0]
        target_ref = 'refs/upstream-tags/' + tag
        git('fetch', '--no-tags', UPSTREAM, f'refs/tags/{tag}:{target_ref}')
        target = git('rev-parse', f'{target_ref}^{{commit}}')
    report.update(target_tag=tag, target_commit=target, trial=trial)
    branch = 'heimdall/' + tag
    if not trial and git('ls-remote', 'origin', 'refs/heads/' + branch):
        git('fetch', 'origin', 'refs/heads/' + branch)
        report = json.loads(git('show', 'FETCH_HEAD:hack/heimdall/upstream/state/' + tag + '.json'))
        if not args.dry_run:
            validate_proposal(report, branch)
        print(f'::notice::{branch} already proposed; preserving immutable candidate')
        report['notice'] = 'Existing candidate retained; review its PR before the next tag'
        write_report(report, args.output)
        return
    policy = json.loads('\n'.join(line for line in POLICY.read_text().splitlines()
                                  if not line.startswith('#')))
    with tempfile.TemporaryDirectory(prefix='heimdall-series-') as directory:
        git('worktree', 'add', '--detach', directory, target)
        try:
            replay(directory, report, target, policy['commits'], trial=trial)
            write_report(report, args.output)
            if not trial and not args.dry_run:
                publish(directory, report, branch, Path(args.output).with_suffix('.bundle'))
                validate_proposal(report, branch)
                write_report(report, args.output)
        finally:
            git('worktree', 'remove', '--force', directory)


if __name__ == '__main__':
    main()
