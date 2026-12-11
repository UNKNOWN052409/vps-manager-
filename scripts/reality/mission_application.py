#!/usr/bin/env python3
"""Build and drive a real ephemeral Nexus/Sentry pair in private namespaces.

Run only on the authorized head. No install, public listener, deploy or retry.
"""
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import time

ROOT = Path('/root/projects/vps-manager-latest/audit/reality/mission-20261208')


def write(path, value):
    path.write_text(json.dumps(value, indent=2, sort_keys=True)+'\n')


def invoke(argv, out, name, timeout):
    start = time.monotonic()
    try:
        done = subprocess.run(argv, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT, timeout=timeout)
        data, code, error = done.stdout, done.returncode, None
    except subprocess.TimeoutExpired as failure:
        data, code, error = failure.stdout or b'', None, 'TimeoutExpired'
    (out/(name+'.log')).write_bytes(data)
    write(out/(name+'.invocation.json'), {'argv': argv, 'attempts': 1, 'exit_code': code,
          'error': error, 'wall_seconds': time.monotonic()-start,
          'raw_output_sha256': hashlib.sha256(data).hexdigest()})
    return code


def main():
    validation = ROOT/'validation-v2'
    plan = json.loads((validation/'plan.json').read_text())
    transport = json.loads((validation/'transport.json').read_text())
    source = Path('/tmp/omegavps-reality-'+transport['distributed_packet_sha256'][:20])
    expected = plan['source_manifest_sha256']
    output = ROOT/'application'
    output.mkdir(parents=True, exist_ok=False)
    runner = str(source/'scripts/reality/objective_validate.py')
    common = ['--source-root', str(source), '--source-manifest-sha256', expected,
        '--toolchain-root', '/tmp/fabric-audit-tools/go',
        '--gomod-cache', '/tmp/session25-modules-20261208',
        '--toolchain-provenance', 'SUPPLIED_CACHE_NOT_INDEPENDENTLY_ATTESTED']
    build_out = output/'build'
    build = [sys.executable, '-I', runner, 'build']+common+['--output', str(build_out), '--deadline', '600']
    build_code = invoke(build, output, 'build', 1350)
    result = {'schema': 1, 'source_manifest_sha256': expected, 'build_exit_code': build_code,
        'scope': 'One authorized head, private application namespaces; not a multi-physical-host deployment',
        'physical_independence': 'UNKNOWN', 'compiler_provenance': 'SUPPLIED_CACHE_NOT_INDEPENDENTLY_ATTESTED',
        'status': 'BLOCKED', 'attempts': 1}
    if build_code == 0:
        artifacts = build_out/'artifacts'
        probe = [sys.executable, '-I', runner, 'probe']+common+[
            '--output', str(output/'probe'), '--nexus', str(artifacts/'nexus'),
            '--sentry', str(artifacts/'sentry'), '--manifest', str(artifacts/'binary-manifest.json'),
            '--probe-deadline', '180', '--deadline', '240']
        probe_code = invoke(probe, output, 'probe', 330)
        result['probe_exit_code'] = probe_code
        result['status'] = 'PASS' if probe_code == 0 else 'BLOCKED' if probe_code == 3 else 'FAIL'
    else:
        result['reason'] = 'Fresh strict build did not pass; the app was not launched and no older binary was substituted'
    write(output/'summary.json', result)
    print(json.dumps(result, indent=2), flush=True)
    return 0 if result['status']=='PASS' else 1


if __name__=='__main__':
    raise SystemExit(main())
