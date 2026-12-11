"""Verify only the shutdown and Python compatibility changes after full acceptance."""
import concurrent.futures
import hashlib
import json
import sys
import time
from pathlib import Path
from cluster_bootstrap import ensure_go
from final_verify import run

ROOT = Path(__file__).resolve().parents[2]


def main():
    manifest_bytes = (ROOT / 'audit-source-manifest.json').read_bytes()
    manifest = json.loads(manifest_bytes)
    mismatches = [name for name, digest in manifest.items()
                  if not (ROOT / name).is_file()
                  or hashlib.sha256((ROOT / name).read_bytes()).hexdigest() != digest]
    if mismatches:
        raise ValueError('source snapshot mismatch: ' + repr(mismatches))
    go = ensure_go()
    started = time.monotonic()
    commands = [
        ('python', [sys.executable, '-m', 'unittest', 'discover', '-s', 'scripts/tests', '-v'], ROOT, 60),
        ('policy', [sys.executable, 'scripts/check.py', 'policy'], ROOT, 60),
        ('stop_stress', [go, 'test', '-race', '-count=20', '-timeout=90s', '-run',
                         '^TestProcessRuntimeStopAllowsConcurrentMetadataProperty$',
                         './internal/executor'], ROOT / 'sentry', 120),
        ('stop_red_green', [sys.executable, 'scripts/audit/red_green.py', '--case', 'executor_stop'], ROOT, 180),
        ('metadata_red_green', [sys.executable, 'scripts/audit/red_green.py', '--case', 'executor_meta'], ROOT, 180),
        ('lint', [sys.executable, 'scripts/audit/lint.py'], ROOT, 420),
        ('go_format', [str(Path(go).with_name('gofmt')), '-l',
                       *json.loads((ROOT / 'audit-format-files.json').read_text())], ROOT, 60),
    ]

    def check(row):
        name, command, cwd, timeout = row
        result = run(command, cwd=cwd, timeout=timeout)
        if name == 'go_format' and result.get('output', '').strip():
            result['exit_code'] = 1
        print('AUDIT_DELTA_CHECK_JSON ' + json.dumps(dict(name=name, **result), separators=(',', ':')), flush=True)
        return name, result

    def module():
        rows = [run([go, 'build', './...'], ROOT / 'sentry'),
                run([go, 'vet', './...'], ROOT / 'sentry'),
                run([go, 'test', '-race', '-count=1', '-timeout=300s', './...'], ROOT / 'sentry', timeout=360)]
        print('AUDIT_DELTA_MODULE_JSON ' + json.dumps(dict(module='sentry', results=rows), separators=(',', ':')), flush=True)
        return rows

    # Lint and the full module suite can run independently of focused probes.
    with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
        module_future = pool.submit(module)
        lint_future = pool.submit(check, next(row for row in commands if row[0] == 'lint'))
        records = dict(check(row) for row in commands if row[0] != 'lint')
        name, result = lint_future.result()
        records[name] = result
        rows = module_future.result()
    report = dict(source_manifest_sha256=hashlib.sha256(manifest_bytes).hexdigest(),
                  files_checked=len(manifest), seconds=round(time.monotonic() - started, 3),
                  checks=records, modules=dict(sentry=rows))
    output = ROOT / 'audit/context/results/final-delta.json'
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(report, indent=2) + '\n')
    print('AUDIT_DELTA_SUMMARY_JSON ' + json.dumps({k: v for k, v in report.items()
          if k not in ('checks', 'modules')}, separators=(',', ':')), flush=True)
    return int(any(row['exit_code'] for row in records.values())
               or any(row['exit_code'] for row in rows))


if __name__ == '__main__':
    raise SystemExit(main())
