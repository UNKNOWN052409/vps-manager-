#!/usr/bin/env python3
"""Run new regression tests on fixed source and reconstructed inherited source."""
import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile


def run(go, root, module, package, pattern):
    environment = dict(os.environ, GOWORK=str(root/'go.work'))
    argv = [go, 'test', '-race', '-json', '-count=1', '-timeout=180s', '-run', pattern, package]
    done = subprocess.run(argv, cwd=root/module, env=environment,
                          stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=210)
    # Keep complete raw output in the enclosing source-bound log.
    print(done.stdout.decode(errors='replace'), end='', flush=True)
    events = []
    for line in done.stdout.decode(errors='replace').splitlines():
        try:
            value = json.loads(line)
            if isinstance(value, dict) and value.get('Test') and value.get('Action') in ('pass', 'fail', 'skip'):
                events.append({'test': value['Test'], 'action': value['Action']})
        except ValueError:
            pass
    return {'argv': argv, 'exit_code': done.returncode, 'test_events': events}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--lane', choices=('fleet', 'platform'), required=True)
    parser.add_argument('--go', required=True)
    parser.add_argument('--test-pattern', required=True)
    args = parser.parse_args()
    root = Path(__file__).resolve().parents[2]
    module, package, relative = (('nexus', './internal/fleet', 'nexus/internal/fleet/registry.go')
        if args.lane == 'fleet' else ('sentry', './internal/platform', 'sentry/internal/platform/stats.go'))
    original = root/'scripts/reality/mission_preimages'/relative
    if not original.is_file():
        raise ValueError('Original inherited source preimage unavailable')
    fixed = run(args.go, root, module, package, args.test_pattern)
    with tempfile.TemporaryDirectory(prefix='om-control-') as temporary:
        control = Path(temporary)/'source'
        shutil.copytree(root, control, ignore=shutil.ignore_patterns('__pycache__', '.git'))
        shutil.copyfile(original, control/relative)
        if args.lane == 'fleet':
            # The new lifecycle helper did not exist in inherited source. Keep
            # the new assertions and public-path test, but drive their virtual
            # clock helper with the exact inherited pending-registration block.
            text = original.read_text()
            start = text.index('\tr.pending[cmd.CmdID] = pr\n')
            end = text.index('\tr.pendingMu.Unlock()\n\tr.mu.RUnlock()', start)
            inherited_setup = text[start:end].replace('cmd.CmdID', 'pr.cmdID')
            test_path = control/'nexus/internal/fleet/command_deadline_test.go'
            tests = test_path.read_text()
            needle = '\tr.startPendingLocked(ctx, pr)\n'
            if tests.count(needle) != 1:
                raise ValueError('cannot adapt inherited lifecycle helper exactly once')
            test_path.write_text(tests.replace(needle, inherited_setup))
        old = run(args.go, control, module, package, args.test_pattern)
    fixed_passes = [e for e in fixed['test_events'] if e['action'] == 'pass']
    old_failures = [e for e in old['test_events'] if e['action'] == 'fail']
    accepted = fixed['exit_code'] == 0 and bool(fixed_passes) and old['exit_code'] != 0 and bool(old_failures)
    result = {'schema': 1, 'lane': args.lane, 'status': 'PASS' if accepted else 'FAIL',
        'fixed': fixed, 'inherited_source_control': old,
        'control_scope': 'Original tracked source reconstructed from baseline HEAD plus captured dirty patch; new assertions retained. Fleet virtual-time helper inlines the exact inherited lifecycle block because the extracted production helper did not exist before.',
        'acceptance': 'Fixed tests pass; inherited source fails at least one named regression test, not a compile or launch failure',
        'temporary_directory_cleanup': not Path(temporary).exists()}
    print('MISSION_RED_GREEN '+json.dumps(result, separators=(',', ':')), flush=True)
    return 0 if accepted else 1


if __name__ == '__main__':
    raise SystemExit(main())
