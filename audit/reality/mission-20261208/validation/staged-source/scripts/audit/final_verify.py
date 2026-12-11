"""Cluster verification of an immutable, hash-checked working-tree snapshot."""
import argparse
import concurrent.futures
import hashlib
import importlib.util
import json
import os
import re
import subprocess
import sys
import time
from pathlib import Path
from cluster_bootstrap import ensure_go

ROOT = Path(__file__).resolve().parents[2]

def run(args, cwd=ROOT, env=None, timeout=600):
    start = time.monotonic()
    try:
        p = subprocess.run(args, cwd=cwd, env=env, text=True,
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                           timeout=timeout, check=False)
        return dict(command=args, exit_code=p.returncode,
                    seconds=round(time.monotonic() - start, 3),
                    output=p.stdout[-15000:],
                    output_sha256=hashlib.sha256(p.stdout.encode()).hexdigest(),
                    observed_test_failures=re.findall(r'(?m)^--- FAIL: (.+)$', p.stdout),
                    failure_details=re.findall(r'(?m)^--- FAIL: [^\n]+(?:\n[ \t]+[^\n]*){0,20}', p.stdout),
                    race_warnings=p.stdout.count('WARNING: DATA RACE'))
    except (OSError, subprocess.TimeoutExpired) as e:
        return dict(command=args, exit_code=1,
                    seconds=round(time.monotonic() - start, 3), error=str(e))

def workspace():
    spec = importlib.util.spec_from_file_location('check', ROOT / 'scripts/check.py')
    check = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(check)
    return check.workspace(ROOT)[1]

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('phase', choices=['core', 'contracts', 'tools', 'races', 'repairs'])
    parser.add_argument('--only', action='append', choices=[
        'lint', 'invariants', 'benchmark', 'workflow_lint', 'go_format'])
    a = parser.parse_args()
    if a.only and a.phase != 'tools':
        parser.error('--only requires the tools phase')
    manifest = json.loads((ROOT / 'audit-source-manifest.json').read_text())
    mismatches = [n for n, h in manifest.items()
                  if not (ROOT / n).is_file()
                  or hashlib.sha256((ROOT / n).read_bytes()).hexdigest() != h]
    if mismatches:
        print('AUDIT_FINAL_SNAPSHOT_JSON ' + json.dumps(dict(exit_code=1, mismatches=mismatches)))
        return 1
    go = ensure_go()
    results = {}
    start = time.monotonic()

    if a.phase in ('core', 'races'):
        def module_task(module):
            if a.phase == 'races':
                rows = [run([go, 'test', '-race', '-count=1', '-timeout=300s', './...'],
                            ROOT / module, timeout=360)]
            else:
                rows = [run([go, 'build', './...'], ROOT / module),
                        run([go, 'vet', './...'], ROOT / module),
                        run([go, 'test', '-count=1', '-timeout=300s', './...'],
                            ROOT / module, timeout=330)]
            print('AUDIT_FINAL_MODULE_JSON ' + json.dumps(
                dict(phase=a.phase, module=module, results=rows), separators=(',', ':')), flush=True)
            return module, rows
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
            results = dict(pool.map(module_task, workspace()))
    elif a.phase == 'contracts':
        commands = [
            ('python', [sys.executable, '-m', 'unittest', 'discover', '-s', 'scripts/tests', '-v'], ROOT, None, 60),
            ('policy', [sys.executable, 'scripts/check.py', 'policy'], ROOT, None, 60),
            ('protocol386', [go, 'test', '-count=1', './...'], ROOT / 'protocol', dict(os.environ, GOARCH='386', CGO_ENABLED='0'), 120),
            ('race_nexus_properties', [go, 'test', '-race', '-count=1', '-timeout=180s', './internal/auth', './internal/adapter', './internal/lb', './internal/ddos', './internal/gpumanager', './internal/evolution'], ROOT / 'nexus', None, 240),
            ('race_sentry', [go, 'test', '-race', '-count=1', '-timeout=180s', './cmd/agent'], ROOT / 'sentry', None, 240),
            ('race_protocol', [go, 'test', '-race', '-count=1', './...'], ROOT / 'protocol', None, 120),
            ('stress_admission', [go, 'test', '-race', '-count=20', '-run', 'TestPropertyConcurrentAdmissionRespectsCapacity|TestAdmissionConcurrentCompletionReleasesOnce|TestAdmissionGuardCompatibility', './internal/lb'], ROOT / 'nexus', None, 120),
            ('red_green', [sys.executable, 'scripts/audit/red_green.py'], ROOT, None, 240),
        ]
        for name in ['FuzzUnmarshalEnvBinary', 'FuzzUnmarshalStreamDataBinary']:
            commands.append((name, [go, 'test', '-run', '^$', '-fuzz', '^' + name + '$', '-fuzztime=5s', '-parallel=2'], ROOT / 'protocol', None, 120))
        for name, args, cwd, env, timeout in commands:
            results[name] = run(args, cwd, env, timeout)
            print('AUDIT_FINAL_CHECK_JSON ' + json.dumps(dict(name=name, **results[name]), separators=(',', ':')), flush=True)
    elif a.phase == 'repairs':
        commands = [
            ('python', [sys.executable, '-m', 'unittest', 'discover', '-s', 'scripts/tests', '-v']),
            ('policy', [sys.executable, 'scripts/check.py', 'policy']),
            ('sentry_build', [go, 'build', './...']),
            ('sentry_vet', [go, 'vet', './...']),
            ('sentry_tests', [go, 'test', '-count=1', '-timeout=300s', './...']),
            ('sendloop_stress', [go, 'test', '-race', '-count=20', '-timeout=180s', '-run', '^TestSendLoop(SendsResult|SendsStateEvent|SendsStreamFrame|KeepaliveCancel)$', './cmd/agent']),
            ('terminal_red_green', [sys.executable, 'scripts/audit/red_green.py', '--case', 'terminal']),
            ('package_graph', [sys.executable, 'scripts/audit/graph_verify.py']),
        ]
        for name, args in commands:
            cwd = ROOT / 'sentry' if name.startswith('sentry_') or name == 'sendloop_stress' else ROOT
            results[name] = run(args, cwd=cwd, timeout=360)
            print('AUDIT_FINAL_CHECK_JSON ' + json.dumps(dict(name=name, **results[name]), separators=(',', ':')), flush=True)
    else:
        if not a.only or 'invariants' in a.only:
            results['proof_install'] = run([sys.executable, '-m', 'pip', 'install', '--quiet', 'z3-solver==4.13.3'], timeout=120)
            print('AUDIT_FINAL_TOOL_JSON ' + json.dumps(dict(name='proof_install', **results['proof_install']), separators=(',', ':')), flush=True)
        for name, args in [
            ('lint', [sys.executable, 'scripts/audit/lint.py']),
            ('invariants', [sys.executable, 'scripts/audit/invariants.py']),
            ('benchmark', [sys.executable, 'scripts/audit/benchmark.py']),
            ('workflow_lint', [go, 'run', 'github.com/rhysd/actionlint/cmd/actionlint@v1.7.7', '-shellcheck=', '-pyflakes=', '.github/workflows/ci.yml', '.github/workflows/release.yml']),
            ('go_format', [str(Path(go).with_name('gofmt')), '-l', *json.loads((ROOT / 'audit-format-files.json').read_text())]),
        ]:
            if a.only and name not in a.only:
                continue
            results[name] = run(args, timeout=420 if name == 'lint' else 240)
            if name == 'go_format' and results[name].get('output', '').strip():
                results[name]['exit_code'] = 1
            print('AUDIT_FINAL_TOOL_JSON ' + json.dumps(dict(name=name, **results[name]), separators=(',', ':')), flush=True)
    report = dict(phase=a.phase,
                  source_manifest_sha256=hashlib.sha256((ROOT / 'audit-source-manifest.json').read_bytes()).hexdigest(),
                  files_checked=len(manifest), seconds=round(time.monotonic() - start, 3), results=results)
    output = ROOT / 'audit/context/results' / ('final-' + a.phase + '.json')
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(report, indent=2) + '\n')
    print('AUDIT_FINAL_SUMMARY_JSON ' + json.dumps({k: v for k, v in report.items() if k != 'results'}, separators=(',', ':')), flush=True)
    rows = [x for v in results.values() for x in (v if isinstance(v, list) else [v])]
    return int(any(x['exit_code'] for x in rows))

if __name__ == '__main__':
    raise SystemExit(main())
