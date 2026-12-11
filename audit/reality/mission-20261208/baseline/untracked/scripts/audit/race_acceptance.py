"""Validate the final local race repairs on a hash-bound cluster snapshot."""
import argparse
import concurrent.futures
import hashlib
import json
import subprocess
import sys
import time
from pathlib import Path
from cluster_bootstrap import ensure_go
from final_verify import run, workspace
ROOT = Path(__file__).resolve().parents[2]

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--sentry-only', action='store_true')
    parser.add_argument('--repaired-only', action='store_true')
    args = parser.parse_args()
    manifest_bytes = (ROOT / 'audit-source-manifest.json').read_bytes()
    manifest = json.loads(manifest_bytes)
    mismatches = [n for n, digest in manifest.items()
                  if not (ROOT / n).is_file()
                  or hashlib.sha256((ROOT / n).read_bytes()).hexdigest() != digest]
    if mismatches:
        raise ValueError('source snapshot mismatch: ' + repr(mismatches))
    go = ensure_go()
    started = time.monotonic()
    records = {}
    commands = [
        ('python', [sys.executable, '-m', 'unittest', 'discover', '-s', 'scripts/tests', '-v'], ROOT, 60),
        ('policy', [sys.executable, 'scripts/check.py', 'policy'], ROOT, 60),
        ('thermal_stress', [go, 'test', '-race', '-count=20', '-timeout=90s', '-run', '^TestProperty(StartStopOwnsWorkerGeneration|ConcurrentStartStopTerminates)$', './internal/bandwidth_merger/thermal'], ROOT / 'nexus', 120),
        ('snapshot_stress', [go, 'test', '-race', '-count=20', '-timeout=90s', '-run', '^Test(ProcessRuntimeMetadataSnapshotsDoNotAlias|ProcessRuntimeMetadataSnapshotStableDuringReaping|ManagerProcessSnapshotsDoNotAlias|ManagerExecuteAsyncReturnsLaunchSnapshot|ProcessRuntimeLaunchMetadataIsCallerOwned)$', './internal/executor'], ROOT / 'sentry', 120),
        ('client_stress', [go, 'test', '-race', '-count=20', '-timeout=90s', '-run', '^TestSocks5HandshakeThroughTunnel$', './cmd/omegavps'], ROOT / 'client', 120),
        ('terminal_reader_stress', [go, 'test', '-race', '-count=20', '-timeout=90s', '-run', '^Test(SessionReadPartitionProperty|SessionReadZeroLengthDoesNotWaitOrConsume|SessionConcurrentReadsPreserveAllBytes|AttachInputFinalBytesBeforeErrorProperty|AttachInputSkipsEmptyReads)$', './internal/terminal'], ROOT / 'sentry', 120),
        ('terminal_reader_red_green', [sys.executable, 'scripts/audit/red_green.py', '--case', 'terminal_reader'], ROOT, 240),
        ('deployment_stress', [go, 'test', '-race', '-count=20', '-timeout=90s', '-run', '^Test(DeploymentSnapshotOwnershipProperty|StartDeploymentSnapshotLifecycleProperty|DeploymentSnapshotConcurrentCoherence)$', './internal/deploy'], ROOT / 'nexus', 120),
        ('deployment_red_green', [sys.executable, 'scripts/audit/red_green.py', '--case', 'deployment'], ROOT, 240),
        ('terminal_ownership_stress', [go, 'test', '-race', '-count=20', '-timeout=90s', '-run', '^Test(SessionWriteOwnsOutputProperty|AttachOwnsInputProperty)$', './internal/terminal'], ROOT / 'sentry', 120),
        ('terminal_ownership_red_green', [sys.executable, 'scripts/audit/red_green.py', '--case', 'terminal'], ROOT, 240),
        ('readloop_stress', [go, 'test', '-race', '-count=20', '-timeout=150s', '-run', '^TestReadLoopReceivesCmd$', './cmd/agent'], ROOT / 'sentry', 180),
        ('lifecycle_stress', [go, 'test', '-race', '-count=20', '-timeout=150s', '-run', '^Test(KillCellMigratesWorkload|TTLPreDrain|KillMultiCellIntentCompletes|ConcurrentCrashStormHeals)$', './internal/lifecycle'], ROOT / 'nexus', 180),
        ('workload_pragma_stress', [go, 'test', '-race', '-count=20', '-timeout=90s', '-run', '^TestWorkloadSQLiteConnectionPragmasProperty$', './internal/workload'], ROOT / 'nexus', 120),
        ('workload_pragma_red_green', [sys.executable, 'scripts/audit/red_green.py', '--case', 'workload_pragma'], ROOT, 240),
        ('executor_meta_red_green', [sys.executable, 'scripts/audit/red_green.py', '--case', 'executor_meta'], ROOT, 240),
        ('executor_process_red_green', [sys.executable, 'scripts/audit/red_green.py', '--case', 'executor_process'], ROOT, 240),
    ]
    if args.repaired_only:
        commands = [row for row in commands if row[0] in {
            'python', 'policy', 'snapshot_stress', 'terminal_ownership_stress',
            'terminal_ownership_red_green', 'readloop_stress', 'lifecycle_stress',
            'workload_pragma_stress', 'workload_pragma_red_green',
            'executor_meta_red_green', 'executor_process_red_green'}]
    if args.sentry_only:
        commands = [row for row in commands if row[0] in {
            'python', 'policy', 'snapshot_stress',
            'executor_meta_red_green', 'executor_process_red_green'}]
    sentry_only = args.sentry_only
    repaired_only = args.repaired_only
    for name, args, cwd, timeout in commands:
        records[name] = run(args, cwd=cwd, timeout=timeout)
        print('AUDIT_ACCEPT_CHECK_JSON ' + json.dumps(dict(name=name, **records[name]), separators=(',', ':')), flush=True)
    def module_task(module):
        rows = [run([go, 'build', './...'], ROOT / module),
                run([go, 'vet', './...'], ROOT / module),
                run([go, 'test', '-race', '-count=1', '-timeout=300s', './...'], ROOT / module, timeout=360)]
        print('AUDIT_ACCEPT_MODULE_JSON ' + json.dumps(dict(module=module, results=rows), separators=(',', ':')), flush=True)
        return module, rows
    with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
        modules = dict(pool.map(module_task, ['sentry'] if sentry_only else ['sentry', 'nexus'] if repaired_only else workspace()))
    for name, args in [
        ('lint', [sys.executable, 'scripts/audit/lint.py']),
        ('workflow_lint', [go, 'run', 'github.com/rhysd/actionlint/cmd/actionlint@v1.7.7', '-shellcheck=', '-pyflakes=', '.github/workflows/ci.yml', '.github/workflows/release.yml']),
        ('go_format', [str(Path(go).with_name('gofmt')), '-l', *json.loads((ROOT / 'audit-format-files.json').read_text())]),
    ]:
        records[name] = run(args, timeout=420 if name == 'lint' else 240)
        if name == 'go_format' and records[name].get('output', '').strip():
            records[name]['exit_code'] = 1
        print('AUDIT_ACCEPT_CHECK_JSON ' + json.dumps(dict(name=name, **records[name]), separators=(',', ':')), flush=True)
    report = dict(scope='sentry' if sentry_only else 'repairs' if repaired_only else 'workspace', source_manifest_sha256=hashlib.sha256(manifest_bytes).hexdigest(),
                  files_checked=len(manifest), seconds=round(time.monotonic() - started, 3),
                  checks=records, modules=modules)
    output = ROOT / 'audit/context/results' / ('final-acceptance-sentry.json' if sentry_only else 'final-acceptance-repairs.json' if repaired_only else 'final-acceptance.json')
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(report, indent=2) + '\n')
    print('AUDIT_ACCEPT_SUMMARY_JSON ' + json.dumps({k:v for k,v in report.items() if k not in ('checks','modules')}, separators=(',', ':')), flush=True)
    return int(any(row['exit_code'] for row in records.values())
               or any(row['exit_code'] for rows in modules.values() for row in rows))
if __name__ == '__main__':
    raise SystemExit(main())
