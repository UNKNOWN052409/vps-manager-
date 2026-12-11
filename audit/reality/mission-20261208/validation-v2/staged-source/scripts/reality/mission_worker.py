#!/usr/bin/env python3
"""Run one registered source-bound check once and emit its bounded evidence."""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tempfile
import time
import zlib


def existing(path, directory=False):
    try:
        p = Path(path)
        return p.is_dir() if directory else p.is_file()
    except OSError:
        return False


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('source', type=Path)
    parser.add_argument('plan_base64')
    args = parser.parse_args()
    source = args.source.resolve()
    raw_plan = base64.b64decode(args.plan_base64, validate=True)
    if len(raw_plan) > 128 * 1024:
        raise ValueError('plan size limit')
    plan = json.loads(raw_plan)
    job = plan['jobs'][0]
    if len(plan['jobs']) != 1:
        raise ValueError('one registered job required')
    start = time.monotonic()
    allowed = sorted(os.sched_getaffinity(0))
    os.sched_setaffinity(0, allowed[:2])
    result = {'schema': 1, 'id': job['id'], 'hostname': platform.node(), 'attempts': 1,
              'source_manifest_sha256': plan['source_manifest_sha256'],
              'plan_sha256': hashlib.sha256(raw_plan).hexdigest(),
              'physical_independence': 'UNKNOWN', 'affinity_before': allowed,
              'affinity_after': sorted(os.sched_getaffinity(0)), 'files': {},
              'compiler_provenance': 'SUPPLIED_CACHE_NOT_INDEPENDENTLY_ATTESTED',
              'status': 'BLOCKED'}
    toolchain = next((Path(p) for p in ('/tmp/fabric-audit-tools/go', '/usr/local/go',
                    '/opt/magpie-go-share-vps/go') if existing(Path(p)/'bin/go')), None)
    node_bin = next((Path(p) for p in ('/tmp/omega-objective-tools/nodebin',
                    '/tmp/fabric-audit-tools/node/bin', '/usr/bin') if existing(Path(p)/'node')), Path('/usr/bin'))
    caches = [p for p in ('/tmp/session25-modules-20261208', '/tmp/omega-objective-gomod-v2',
              '/tmp/omega-objective-gomod', str(Path.home()/'go/pkg/mod')) if existing(p, True)]
    result['prerequisites'] = {'toolchain': str(toolchain) if toolchain else None,
                               'module_caches': caches, 'node_bin': str(node_bin)}
    if toolchain:
        result['go_binary_sha256'] = hashlib.sha256((toolchain/'bin/go').read_bytes()).hexdigest()
    with tempfile.TemporaryDirectory(prefix='omv-') as temporary:
        base = Path(temporary)
        base.chmod(0o755)
        plan_path = base/'plan.json'
        plan_path.write_bytes(raw_plan)
        if toolchain and caches:
            output = base/'check'
            argv = [sys.executable, '-I', str(source/'scripts/reality/objective_cluster.py'),
                    '--source', str(source), '--plan', str(plan_path), '--job', job['id'],
                    '--output', str(output), '--toolchain', str(toolchain),
                    '--gomod', caches[0], '--node-bin', str(node_bin)]
            result['argv'] = argv
            try:
                done = subprocess.run(argv, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                      stdin=subprocess.DEVNULL, timeout=job['timeout_seconds']+120)
                result['exit_code'] = done.returncode
                result['driver_output'] = done.stdout[:32768].decode(errors='replace')
                receipt = output/'receipt.json'
                if receipt.is_file():
                    result['receipt'] = json.loads(receipt.read_text())
                    result['status'] = result['receipt']['status']
                else:
                    result['status'] = 'FAIL_NO_DRIVER_RECEIPT'
            except (OSError, subprocess.TimeoutExpired) as error:
                result['status'] = 'FAIL'
                result['error_type'] = type(error).__name__
            total = 0
            for p in sorted(output.rglob('*')) if output.is_dir() else []:
                if p.is_file() and (p.suffix in ('.json', '.log')):
                    data = p.read_bytes()
                    total += len(data)
                    if total > 24 * 1024 * 1024:
                        result['status'] = 'FAIL_EVIDENCE_BOUND'
                        result['error'] = 'Evidence exceeds 24MiB; no truncation claimed as pass'
                        break
                    result['files'][p.relative_to(output).as_posix()] = {
                        'sha256': hashlib.sha256(data).hexdigest(), 'bytes': len(data),
                        'data_base64': base64.b64encode(data).decode()}
        else:
            result['error'] = 'Existing offline toolchain or module cache is unavailable; no installation attempted'
    result['cleanup_confirmed'] = not base.exists()
    result['cleanup_scope'] = 'Per-job temporary directory; not a system-wide process audit'
    result['wall_seconds'] = time.monotonic()-start
    encoded = base64.b64encode(zlib.compress(json.dumps(result, separators=(',', ':')).encode())).decode()
    print('MISSION_RESULT '+encoded, flush=True)
    return 0 if result['status'] == 'PASS' and result['cleanup_confirmed'] else 1


if __name__ == '__main__':
    raise SystemExit(main())
