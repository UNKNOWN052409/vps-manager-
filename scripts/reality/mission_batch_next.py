#!/usr/bin/env python3
"""Stage reviewed source and run one 20-job validation batch. Never retry a job."""
import base64
import datetime
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tarfile
import time
import traceback
import zlib

OUTPUT = Path('/root/projects/vps-manager-latest/audit/reality/mission-20261209/validation')
UPLOAD = Path('/tmp/omega-mission-20261209-upload')


def digest(data):
    return hashlib.sha256(data).hexdigest()


def write(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(value, indent=2, sort_keys=True)+'\n')


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def extract(archive, root):
    root.mkdir(parents=True, exist_ok=False)
    with tarfile.open(archive, 'r:') as stream:
        members = stream.getmembers()
        if len(members) > 6000 or sum(m.size for m in members) > 256*1024*1024:
            raise ValueError('source archive bound')
        for member in members:
            parts = Path(member.name).parts
            if (not (member.isfile() or member.isdir()) or member.size > 16*1024*1024 or not parts
                    or '..' in parts or Path(member.name).is_absolute() or '\\' in member.name):
                raise ValueError('source archive contains unsafe entry: '+member.name)
            target = root.joinpath(*parts)
            if member.isdir():
                target.mkdir(parents=True, exist_ok=True)
                continue
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(stream.extractfile(member).read())


def command(argv, cwd, name, timeout=120):
    start = time.monotonic()
    result = subprocess.run(argv, cwd=cwd, capture_output=True, timeout=timeout)
    (OUTPUT/(name+'.stdout.log')).write_bytes(result.stdout)
    (OUTPUT/(name+'.stderr.log')).write_bytes(result.stderr)
    write(OUTPUT/(name+'.json'), {'argv': argv, 'exit_code': result.returncode,
          'attempts': 1, 'wall_seconds': time.monotonic()-start,
          'stdout_sha256': digest(result.stdout), 'stderr_sha256': digest(result.stderr)})
    return result


def main():
    OUTPUT.mkdir(parents=True, exist_ok=False)
    started = time.monotonic()
    archive = (UPLOAD/'source.tar').read_bytes()
    archive_sha = digest(archive)
    source = OUTPUT/'staged-source'
    extract(UPLOAD/'source.tar', source)
    control = OUTPUT/'inherited-source'
    extract(UPLOAD/'baseline-head.tar', control)
    repaired = ['nexus/internal/fleet/registry.go', 'sentry/internal/platform/stats.go']
    line_endings = {}
    for relative in repaired:
        path = control/relative
        data = path.read_bytes()
        normalized = data.replace(b'\r\n', b'\n')
        line_endings[relative] = {'archive_sha256': digest(data), 'lf_sha256': digest(normalized),
            'crlf_pairs': data.count(b'\r\n'), 'method': 'CRLF to LF only; Go source semantics unchanged'}
        path.write_bytes(normalized)
    write(OUTPUT/'baseline-line-endings.json', line_endings)
    apply = command(['git', 'apply', '--include='+repaired[0], '--include='+repaired[1],
                     str(UPLOAD/'baseline.patch')], control, 'baseline-reconstruct')
    if apply.returncode:
        raise ValueError('captured dirty baseline did not reconstruct; do not fake old-source control')
    preimages = {}
    for relative in repaired:
        data = (control/relative).read_bytes()
        target = source/'scripts/reality/mission_preimages'/relative
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)
        preimages[relative] = {'sha256': digest(data), 'bytes': len(data)}
    write(OUTPUT/'baseline-preimages.json', {'head': 'f4fd507c1ce907c4b2ea24d277fa52008f4d3d3f',
        'patch_sha256': digest((UPLOAD/'baseline.patch').read_bytes()), 'files': preimages,
        'scope': 'Inherited dirty tracked source reconstructed through Git patch; line endings use Git canonical form'})
    go = Path('/tmp/fabric-audit-tools/go/bin/go')
    gofmt = go.with_name('gofmt')
    if not go.is_file() or not gofmt.is_file():
        raise FileNotFoundError('existing offline Go/go fmt toolchain unavailable')
    formats = repaired + ['nexus/internal/fleet/command_deadline_test.go',
                          'sentry/internal/platform/sample_freshness_test.go']
    format_before = {p: digest((source/p).read_bytes()) for p in formats}
    formatted = command([str(gofmt), '-w']+[str(source/p) for p in formats], source, 'gofmt')
    if formatted.returncode:
        raise ValueError('Go syntax/format stage failed')
    for relative in formats:
        target = OUTPUT/'formatted'/relative
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes((source/relative).read_bytes())
    write(OUTPUT/'format.json', {'source_before': format_before,
          'source_after': {p:digest((source/p).read_bytes()) for p in formats},
          'go_sha256': digest(go.read_bytes()), 'gofmt_sha256': digest(gofmt.read_bytes()),
          'provenance': 'SUPPLIED_CACHE_NOT_INDEPENDENTLY_ATTESTED'})
    runner = load(source/'scripts/reality/objective_run.py', 'mission_objective')
    distribution = load(source/'scripts/reality/distribute_snapshot.py', 'mission_distribution')
    snapshot = runner.manifest(source)
    files = {row['path']: base64.b64encode((source/row['path']).read_bytes()).decode()
             for row in snapshot['files'] if 'sha256' in row}
    hashes = {row['path']: row['sha256'] for row in snapshot['files'] if 'sha256' in row}
    blob = zlib.compress(json.dumps({'files': files, 'sha256': hashes}, separators=(',', ':')).encode())
    if len(blob) > 16*1024*1024:
        raise ValueError('selected source packet exceeds existing distributor bound')
    packet = OUTPUT/'source.packet.z'
    packet.write_bytes(blob)
    previous = Path.cwd()
    os.chdir(OUTPUT)
    try:
        all_distributed = distribution.distribute(packet)
    finally:
        os.chdir(previous)
    peer_source = Path('/tmp/omegavps-reality-'+digest(blob)[:20])
    distributed_snapshot = runner.manifest(peer_source)
    write(OUTPUT/'source-manifest.json', distributed_snapshot)
    write(OUTPUT/'transport.json', {'incoming_native_tar_sha256': archive_sha,
        'distributed_packet_sha256': digest(blob), 'source_manifest_sha256': distributed_snapshot['sha256'],
        'source_files': distributed_snapshot['file_count'], 'source_bytes': distributed_snapshot['bytes'],
        'all_registered_targets_distributed': all_distributed,
        'scope': 'Source transport; unavailable registration is not retried or a passing worker'})
    jobs = []
    def add(identifier, argv, cwd='.', kind='command', timeout=600, race=False):
        jobs.append({'id': identifier, 'argv': argv, 'cwd': cwd, 'kind': kind,
            'timeout_seconds': timeout, 'output_limit_bytes': 16*1024*1024,
            'race': race, 'attempts': 1, 'cpu_affinity_limit': 2})
    tool = '/toolchain/bin/go'
    def gotest(identifier, module, packages, race=False, timeout=600):
        add(identifier, [tool, 'test']+(['-race'] if race else [])+
            ['-json', '-count=1', '-timeout='+str(timeout-60)+'s']+packages,
            module, 'go-test', timeout, race)
    gotest('fleet-race', 'nexus', ['./internal/fleet'], True)
    gotest('platform-race', 'sentry', ['./internal/platform', './internal/bootstrap'], True)
    gotest('fabric-admission', 'nexus', ['./internal/executor', './internal/universalcomputefabric',
            './internal/planner', './internal/capability'], True)
    gotest('sentry-resource-runtime', 'sentry', ['./internal/resource', './internal/executor', './internal/metrics'], True)
    gotest('protocol-race', 'protocol', ['./...'], True)
    add('nexus-build', [tool, 'build', '-o', '/work/bin/', './cmd/...'], 'nexus')
    add('sentry-build', [tool, 'build', '-o', '/work/bin/', './cmd/...'], 'sentry')
    add('client-build', [tool, 'build', '-o', '/work/bin/', './...'], 'client')
    add('nexus-vet', [tool, 'vet', './internal/fleet', './internal/executor', './internal/universalcomputefabric',
        './internal/planner', './internal/capability', './internal/dashboard', './cmd/server'], 'nexus')
    add('sentry-vet', [tool, 'vet', './internal/platform', './internal/resource', './internal/storage', './cmd/agent'], 'sentry')
    add('python-project', ['python3', '-m', 'unittest', 'discover', '-v', '-s', 'scripts/tests'])
    add('python-evidence-contracts', ['python3', '-m', 'unittest', 'discover', '-v', '-s', 'scripts/reality', '-p', 'test_objective*.py'])
    add('node-api-client', ['node', '--test', 'nexus/internal/traceui/api_client_test.cjs'])
    gotest('storage-agent-race', 'sentry', ['./internal/storage', './cmd/agent'], True)
    gotest('server-dashboard-auth', 'nexus', ['./cmd/server', './internal/dashboard', './internal/auth'], True)
    gotest('client-tests', 'client', ['./...'])
    for lane, test_file in [('fleet', 'nexus/internal/fleet/command_deadline_test.go'),
                             ('platform', 'sentry/internal/platform/sample_freshness_test.go')]:
        names = re.findall(r'^func (Test[A-Za-z0-9_]+)\(t \*testing\.T\)', (source/test_file).read_text(), re.M)
        if not names:
            raise ValueError('new regression test names missing: '+test_file)
        add(lane+'-red-green', ['python3', 'scripts/reality/mission_regression.py', '--lane', lane,
            '--go', tool, '--test-pattern', '^('+'|'.join(names)+')$'], race=True)
    add('architecture-prototype-contracts', ['python3', '-m', 'unittest', 'discover', '-v',
        '-s', 'scripts/reality', '-p', 'test_architecture_experiment.py'])
    add('module-integrity', [tool, 'mod', 'verify'], 'nexus')
    add('strict-namespace-preflight', ['python3', '-I', 'scripts/reality/mission_namespace_preflight.py'],
        '.', 'command', 45)
    if len(jobs) != 21:
        raise ValueError('expected exactly 21 independent registered checks')
    plan = {'schema': 1, 'source_manifest_sha256': distributed_snapshot['sha256'],
            'created_utc': datetime.datetime.now(datetime.timezone.utc).isoformat(),
            'attempts_per_job': 1, 'physical_host_independence': 'UNKNOWN',
            'compiler_provenance': 'SUPPLIED_CACHE_NOT_INDEPENDENTLY_ATTESTED', 'jobs': jobs}
    write(OUTPUT/'plan.json', plan)
    tasks = []
    expected_plan_hashes = {}
    for job in jobs:
        selected = dict(plan, jobs=[job])
        encoded = json.dumps(selected, sort_keys=True, separators=(',', ':')).encode()
        expected_plan_hashes[job['id']] = digest(encoded)
        tasks.append(shlex.join(['python3', '-I', str(peer_source/'scripts/reality/mission_worker.py'),
                               str(peer_source), base64.b64encode(encoded).decode()]))
    tasks_file = OUTPUT/'tasks.txt'
    tasks_file.write_text('\n'.join(tasks)+'\n')
    batch = ['msc', 'rs', 'batch', '--tasks-file', str(tasks_file), '--per-node', '1',
             '--retries', '0', '--timeout', '780', '--min-mem-mb', '1536']
    write(OUTPUT/'execution.json', {'argv': batch, 'jobs': len(jobs), 'max_cpu_per_job': 2,
        'attempts_per_job': 1, 'scope': 'Cooperative registered workers; not security isolation or physical core attestation'})
    environment = dict(os.environ, MSCOMPUTE_TRANSPORT='ssh')
    result = subprocess.run(batch, cwd=OUTPUT, env=environment, capture_output=True, timeout=1000)
    (OUTPUT/'batch.stdout.log').write_bytes(result.stdout)
    (OUTPUT/'batch.stderr.log').write_bytes(result.stderr)
    rows = []
    namespace_observations = []
    for token in re.findall(rb'MISSION_RESULT ([A-Za-z0-9+/=]+)', result.stdout+b'\n'+result.stderr):
        compressed = base64.b64decode(token, validate=True)
        decoder = zlib.decompressobj()
        data = decoder.decompress(compressed, 40*1024*1024+1)
        if len(data) > 40*1024*1024 or not decoder.eof or decoder.unused_data:
            raise ValueError('invalid evidence packet')
        row = json.loads(data)
        identifier = row['id']
        if identifier not in expected_plan_hashes or row['plan_sha256'] != expected_plan_hashes[identifier]:
            raise ValueError('receipt does not match a registered job')
        if row['source_manifest_sha256'] != distributed_snapshot['sha256']:
            raise ValueError('receipt source mismatch')
        if any(r['id'] == identifier for r in rows):
            raise ValueError('duplicate attempt receipt')
        if identifier == 'strict-namespace-preflight':
            marker = 'STRICT_NAMESPACE_RESULT '
            for relative, item in row.get('files', {}).items():
                if relative.endswith('.log'):
                    log_bytes = base64.b64decode(item['data_base64'], validate=True)
                    if digest(log_bytes) != item['sha256'] or len(log_bytes) != item['bytes']:
                        raise ValueError('namespace log evidence hash mismatch')
                    for line in log_bytes.decode(errors='replace').splitlines():
                        if marker in line:
                            namespace_observations.append(json.loads(line.split(marker,1)[1]))
        rows.append(row)
        job_out = OUTPUT/'jobs'/identifier
        for relative, item in row.pop('files').items():
            p = Path(relative)
            if p.is_absolute() or '..' in p.parts:
                raise ValueError('unsafe evidence path')
            content = base64.b64decode(item['data_base64'], validate=True)
            if digest(content) != item['sha256'] or len(content) != item['bytes']:
                raise ValueError('evidence bytes mismatch')
            target = job_out/p
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(content)
        write(job_out/'worker.json', row)
    received = {r['id'] for r in rows}
    missing = [j['id'] for j in jobs if j['id'] not in received]
    passed = [r['id'] for r in rows if r['status'] == 'PASS' and r['cleanup_confirmed']]
    summary = {'schema': 1, 'status': 'PASS' if result.returncode==0 and len(passed)==20 else 'FAIL',
        'jobs_expected': 20, 'jobs_received': len(rows), 'jobs_passed': len(passed),
        'passed': sorted(passed), 'not_passed': sorted(r['id'] for r in rows if r['id'] not in passed),
        'missing': missing, 'batch_exit_code': result.returncode,
        'source_manifest_sha256': distributed_snapshot['sha256'],
        'unique_execution_hostnames': len({r['hostname'] for r in rows}),
        'physical_independence': 'UNKNOWN', 'wall_seconds': time.monotonic()-started,
        'job_wall_seconds_sum': sum(r['wall_seconds'] for r in rows),
        'swarm_speedup': 'NOT_MEASURED_NO_SEQUENTIAL_CONTROL',
        'compiler_provenance': 'SUPPLIED_CACHE_NOT_INDEPENDENTLY_ATTESTED',
        'production_readiness': 'NOT_ESTABLISHED'}
    write(OUTPUT/'summary.json', summary)
    print(json.dumps(summary, indent=2), flush=True)
    return 0 if summary['status']=='PASS' else 1


if __name__ == '__main__':
    try:
        raise SystemExit(main())
    except Exception as error:
        if OUTPUT.is_dir():
            write(OUTPUT/'terminal-error.json', {'status': 'FAILED', 'error_type': type(error).__name__,
                'error': str(error), 'traceback': traceback.format_exc(), 'attempts': 1})
        raise
