#!/usr/bin/env python3
"""Isolated real-Node fixtures. Never invoke a native installer or live Core.

Run via ms-offload from a small stage; only loopback fixture servers are allowed.
--source-root permits a frozen baseline without replacing working-tree sources.
--suite causal selects common-API regressions that fail against the R17 source.
"""
import argparse
import json
import os
import signal
from pathlib import Path
import subprocess
import tempfile
import time

CASES = [
    'download-success', 'download-relative', 'download-absolute', 'download-concurrent', 'download-loop',
    'download-downgrade', 'download-missing-location', 'download-404',
    'download-short', 'download-html', 'download-wrong-pin', 'download-truncated',
    'download-deadline', 'download-plain-http', 'download-untrusted-tls',
    'cache-valid', 'cache-no-pin', 'cache-wrong-pin', 'cache-invalid-preserved',
    'cache-symlink', 'cache-repair', 'mirror-runtime', 'mirror-postinstall',
    'election-success', 'election-exit', 'election-timeout', 'election-wrong-id',
    'election-port-busy', 'election-spawn-error', 'election-opt-out', 'health-valid', 'health-status',
    'health-substring', 'health-wrong-id', 'health-untrusted',
    'capacity-vps', 'capacity-modal', 'capacity-laptop', 'capacity-tiny',
    'proxy-default', 'proxy-remote-no-optin', 'proxy-remote-no-auth',
    'proxy-reuse-core-token', 'proxy-remote-auth', 'proxy-bind-failure', 'phone-main-default', 'help',
]
CAUSAL = [
    'download-relative', 'download-absolute', 'download-wrong-pin', 'download-short',
    'download-html', 'cache-no-pin', 'cache-wrong-pin', 'cache-invalid-preserved', 'mirror-runtime',
    'election-success', 'election-exit', 'election-timeout', 'election-spawn-error', 'election-opt-out',
    'health-status', 'health-substring', 'health-wrong-id', 'health-untrusted',
    'capacity-vps', 'capacity-modal', 'capacity-laptop', 'capacity-tiny',
    'phone-main-default', 'proxy-remote-no-optin', 'proxy-remote-no-auth',
    'proxy-reuse-core-token', 'help',
]


def run(source_root, suite):
    fixture = Path(__file__).with_name('test_cell32_fixture.js').resolve()
    results = []
    started = time.monotonic()
    with tempfile.TemporaryDirectory(prefix='cell32-suite-') as temp:
        cert, key = Path(temp) / 'cert.pem', Path(temp) / 'key.pem'
        subprocess.run([
            'openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1',
            '-subj', '/CN=localhost', '-addext', 'subjectAltName=DNS:localhost,IP:127.0.0.1',
            '-keyout', str(key), '-out', str(cert),
        ], check=True, capture_output=True, timeout=20)
        for case in CAUSAL if suite == 'causal' else CASES:
            env = {k: v for k, v in os.environ.items() if not k.startswith(('FABRIC_', 'NEXUS_', 'NODE_'))}
            if case not in ('health-untrusted', 'download-untrusted-tls'):
                env['NODE_EXTRA_CA_CERTS'] = str(cert)
            try:
                proc = subprocess.Popen(['node', str(fixture), str(source_root), case, str(cert), str(key)],
                                        env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                        text=True, start_new_session=True)
                stdout, stderr = proc.communicate(timeout=5)
                result = {'case': case, 'passed': proc.returncode == 0, 'exit': proc.returncode,
                          'stdout': stdout.strip(), 'stderr': stderr.strip()}
            except subprocess.TimeoutExpired as exc:
                os.killpg(proc.pid, signal.SIGKILL)
                proc.communicate()
                result = {'case': case, 'passed': False, 'timeout': 5,
                          'stderr': (exc.stderr or b'').decode(errors='replace') if isinstance(exc.stderr, bytes) else exc.stderr}
            results.append(result)
            print(('PASS ' if result['passed'] else 'FAIL ') + case, flush=True)
        # Exercise the actual hook with a test-only transport failure preload.
        # This never contacts either mutable CDN, including on the baseline.
        isolated = Path(temp) / 'postinstall'
        isolated.mkdir()
        (isolated / 'install.js').write_bytes((source_root / 'packages/fabric-cell/install.js').read_bytes())
        if suite != 'causal':
            proc = subprocess.run(['node', str(isolated / 'install.js')], env=env,
                                  capture_output=True, text=True, timeout=5)
            results.append({'case': 'postinstall-entry-nonzero', 'passed': proc.returncode != 0,
                            'exit': proc.returncode, 'stderr': proc.stderr.strip()})
        preload = isolated / 'transport-failure.js'
        preload.write_text("const {EventEmitter}=require('events');"
                           "require('fs').createWriteStream=()=>Object.assign(new EventEmitter(),{close(){}});"
                           "require('https').get=()=>{const r=new EventEmitter();r.setTimeout=()=>r;"
                           "process.nextTick(()=>r.emit('error',Error('fixture transport failure')));return r;};\n")
        env['FABRIC_SHA256'] = '0' * 64
        proc = subprocess.run(['node', '-r', str(preload), str(isolated / 'install.js')], env=env,
                              capture_output=True, text=True, timeout=5)
        results.append({'case': 'postinstall-transport-nonzero',
                        'passed': proc.returncode != 0 and 'fixture transport failure' in proc.stderr,
                        'exit': proc.returncode, 'stderr': proc.stderr.strip()})
    return {'suite': suite, 'effective_uid': os.geteuid(), 'total': len(results), 'passed': sum(r['passed'] for r in results),
            'failed': sum(not r['passed'] for r in results), 'seconds': round(time.monotonic() - started, 3),
            'results': results}


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source-root', type=Path, default=Path(__file__).resolve().parents[2])
    parser.add_argument('--suite', choices=['all', 'causal'], default='all')
    parser.add_argument('--json-output', type=Path)
    args = parser.parse_args()
    report = run(args.source_root.resolve(), args.suite)
    if args.json_output:
        args.json_output.write_text(json.dumps(report, indent=2) + '\n', encoding='utf-8')
    print(json.dumps({k: v for k, v in report.items() if k != 'results'}))
    raise SystemExit(bool(report['failed']))
