"""Exclusive source08 pilot; source bytes and real SSH programs stay frozen."""
import sys
sys.dont_write_bytecode = True
import base64
import concurrent.futures
import copy
import datetime
import hashlib
import inspect
import json
import os
import pathlib
import platform
import resource
import threading
import time
import traceback

ROOT = pathlib.Path(__file__).resolve().parent
SEAL_BYTES = (ROOT / 'exclusive-candidate.json').read_bytes()
SEAL = json.loads(SEAL_BYTES)
SHA = lambda value: hashlib.sha256(value).hexdigest()
for name, expected in SEAL['staged_files'].items():
    if SHA((ROOT / name).read_bytes()) != expected:
        raise ValueError('exclusive source08 candidate changed: ' + name)
resource.setrlimit(resource.RLIMIT_FSIZE, (16 * 1024**2, 16 * 1024**2))
resource.setrlimit(resource.RLIMIT_CPU, (180, 180))
sys.path.insert(0, str(ROOT / 'scripts/reality'))
import elastic_ssh as repair

if not repair.distribution.REGISTRY.is_file():
    raise RuntimeError('trusted controller registry absent; refuse head substitution')
ARCHIVE = repair.Archive(ROOT / 'source08-packet.json.z')
ORACLE = json.loads((ROOT / 'format-oracle-08.json').read_text())
MASTER = json.loads((ROOT / 'master-source08-closure.json').read_text())
if not (ARCHIVE.sha256 == SEAL['archive_sha256'] == MASTER['archive_sha256']
        == ORACLE['archive_sha256'] and len(ARCHIVE.files) == 761
        and ARCHIVE.files == ORACLE['final_source_sha256']
        and MASTER['state'] == 'CLOSED_FOR_FRESH_BUILD_LIVE_AND_ELASTIC_VALIDATION'
        and SHA((ROOT / 'format-oracle-08.json').read_bytes()) == MASTER['format_oracle_sha256']):
    raise ValueError('complete source08 closure/manifest differs')
for name in SEAL['controller_sources']:
    if (ROOT / name).read_bytes() != ARCHIVE.contents[name]:
        raise ValueError('controller source differs from closed archive: ' + name)
VALUES = json.loads((ROOT / 'tasks.json').read_text())
if len(VALUES) != 2 or any(v['job']['cohort_id'] != SEAL['cohort_id'] for v in VALUES):
    raise ValueError('exclusive source08 task contract differs')

OUT = ROOT / 'outputs'
OUT.mkdir(mode=0o700)
(OUT / 'transcripts').mkdir(mode=0o700)
LOCK = threading.RLock()
CONTEXT = threading.local()
COUNTER = 0
REGISTRY_COUNT = 0
REGISTRY_SEEN = set()
PREFERRED = {'node-19': 0, 'node-15': 1}
BEGAN = time.monotonic()
NOW = lambda: datetime.datetime.now(datetime.timezone.utc).isoformat()


def write(name, value):
    with (OUT / name).open('x') as stream:
        json.dump(value, stream, indent=2)
        stream.write('\n')


def journal(name, value):
    with LOCK:
        with (OUT / name).open('a') as stream:
            stream.write(json.dumps(value, separators=(',', ':')) + '\n')


def next_operation():
    global COUNTER
    with LOCK:
        COUNTER += 1
        return '%04d' % COUNTER


def capture_pipe(stdout, stderr, returncode, sent):
    """Retain actual bounded pipe bytes; never manufacture network results."""
    operation = getattr(CONTEXT, 'operation', None)
    if operation is None:
        raise RuntimeError('unattributed bounded subprocess')
    for suffix, data in [('stdout.bin', stdout), ('stderr.bin', stderr)]:
        (OUT / 'transcripts' / (operation + '.' + suffix)).write_bytes(data)
    journal('pipe-transcripts.jsonl', {
        'operation': operation, 'at_utc': NOW(), 'returncode': returncode,
        'stdout_bytes': len(stdout), 'stdout_sha256': SHA(stdout),
        'stderr_bytes': len(stderr), 'stderr_sha256': SHA(stderr),
        'stdin_sent_bytes': sent,
    })


# Add an observation in the transport's existing finally block. Its process,
# deadlines, limits, return values and exceptions are otherwise identical.
PIPE_SOURCE = inspect.getsource(repair.bounded_process)
PIPE_ANCHOR = '    finally:\n        selector.close()'
if PIPE_SOURCE.count(PIPE_ANCHOR) != 1:
    raise ValueError('frozen pipe instrumentation boundary differs')
PIPE_OBSERVED = PIPE_SOURCE.replace(PIPE_ANCHOR,
    '    finally:\n        _pilot_capture(bytes(captured), bytes(errors), process.returncode, sent)\n        selector.close()')
PIPE_NAMESPACE = dict(repair.__dict__, _pilot_capture=capture_pipe)
exec(compile(PIPE_OBSERVED, '<source08-bounded-pipe-with-transcript>', 'exec'), PIPE_NAMESPACE)
repair.bounded_process = PIPE_NAMESPACE['bounded_process']
RAW_SSH = repair.SSH()
PROGRAMS = {SHA(code.encode()): name for name, code in [
    ('INSPECT', repair.INSPECT), ('STAGE', repair.STAGE),
    ('EXECUTE', repair.EXECUTE), ('COLLECT', repair.COLLECT)]}


def actual_ssh(target, program, args=(), **kwargs):
    operation = next_operation()
    CONTEXT.operation = operation
    CONTEXT.last_operation = operation
    phase = PROGRAMS.get(SHA(program.encode()), 'CONTROL_WITNESS')
    started = time.monotonic()
    row = {'operation': operation, 'phase': phase,
           'target': {'name': target.name, 'host': target.host},
           'at_utc': NOW(), 'program_sha256': SHA(program.encode()),
           'arguments_sha256': SHA(repair.canonical(list(map(str, args)))),
           'stdin_bytes': len(kwargs.get('data', b'')),
           'stdin_sha256': SHA(kwargs.get('data', b''))}
    journal('ssh-operations.jsonl', dict(row, event='STARTED'))
    try:
        value = RAW_SSH(target, program, args, **kwargs)
        journal('ssh-operations.jsonl', dict(row, event='FINISHED', status='RETURNED',
                elapsed_seconds=time.monotonic() - started, result=value))
        print(json.dumps({'event': 'SSH_FINISHED', 'operation': operation,
                          'phase': phase, 'target': target.name, 'status': 'RETURNED'}), flush=True)
        return value
    except Exception as error:
        journal('ssh-operations.jsonl', dict(row, event='FINISHED', status='ERROR',
                elapsed_seconds=time.monotonic() - started, error=repair.exception_evidence(error)))
        print(json.dumps({'event': 'SSH_FINISHED', 'operation': operation,
                          'phase': phase, 'target': target.name,
                          'status': 'ERROR', 'error': str(error)[:240]}), flush=True)
        raise
    finally:
        CONTEXT.operation = None


def registry():
    global REGISTRY_COUNT
    before = repair.distribution.REGISTRY.read_bytes()
    rows = repair.distribution.registered_targets()
    after = repair.distribution.REGISTRY.read_bytes()
    if before != after:
        raise ValueError('authoritative registry changed during observation')
    if not 1 <= len(rows) <= 20:
        raise ValueError('registered peer count exceeds bounded pilot')
    fingerprint = SHA(before)
    with LOCK:
        REGISTRY_COUNT += 1
        entry = {'at_utc': NOW(), 'sequence': REGISTRY_COUNT,
                 'registry_sha256': fingerprint, 'target_count': len(rows)}
        if fingerprint not in REGISTRY_SEEN:
            entry['targets'] = rows
            REGISTRY_SEEN.add(fingerprint)
        journal('registry-observations.jsonl', entry)
    return sorted(rows, key=lambda row: (PREFERRED.get(row['name'], 2), row['name']))


ADAPTER = repair.SSHAdapter(ARCHIVE, OUT / 'receipts', registry=registry,
                           ssh=actual_ssh, worker_memory_bytes=536870912)
TASKS = [repair.Task(**value) for value in VALUES]
for task in TASKS:
    ADAPTER.validate_task(task)
MANIFEST = {'archive_sha256': ARCHIVE.sha256,
            'files_sha256': SHA(repair.canonical(ARCHIVE.files))}
B64 = lambda value: base64.b64encode(repair.canonical(value)).decode()
STARTED = NOW()
write('execution-start.json', {
    'schema': 1, 'started_utc': STARTED, 'cohort_id': SEAL['cohort_id'],
    'archive_sha256': ARCHIVE.sha256, 'exclusive_candidate_sha256': SHA(SEAL_BYTES),
    'format_oracle_sha256': MASTER['format_oracle_sha256'], 'source_count': 761,
    'controller': {'hostname': platform.node(), 'pid': os.getpid(),
                   'runtime_identity': ADAPTER.head_runtime},
    'tasks': [task.id for task in TASKS], 'completed71_or82_suite_rerun': False,
    'bounds': SEAL['bounds'], 'original_pipe_sha256': SHA(PIPE_SOURCE.encode()),
    'observed_pipe_sha256': SHA(PIPE_OBSERVED.encode()),
    'transport_instrumentation': 'Only retain actual stdout/stderr in the existing finally block.',
})


def budget():
    if time.monotonic() - BEGAN > 240:
        raise TimeoutError('bounded source08 pilot pre-execution wall budget exhausted')


def preflight(row):
    started = time.monotonic()
    target = repair.Target(**row)
    try:
        value = ADAPTER.call(target, repair.INSPECT,
            [ARCHIVE.remote_root, B64(MANIFEST), ADAPTER.memory_cap,
             ADAPTER.identity_contract()], timeout=12)
        ADAPTER.validate_peer(value)
        record = {'target': row, 'status': 'IDENTITY_PROVEN_RESOURCE_SAMPLE_ONLY',
                  'observation': value, 'elapsed_seconds': time.monotonic() - started,
                  'scheduler_admission': 'NOT_YET_EVALUATED'}
    except Exception as error:
        record = {'target': row, 'status': 'INSPECTION_FAILED',
                  'error': repair.exception_evidence(error),
                  'elapsed_seconds': time.monotonic() - started}
    journal('preflight-discovery.jsonl', record)
    return record


def args_for(phase, contract, node):
    encoded = B64(contract)
    if phase == 'INSPECT':
        return [ARCHIVE.remote_root, B64(MANIFEST), ADAPTER.memory_cap, encoded]
    if phase == 'STAGE':
        return [ARCHIVE.sha256,
                base64.b64encode(repair.distribution.INSTALL.encode()).decode(), node, encoded]
    return [ARCHIVE.remote_root, B64({'id': 'ELASTIC08-P01-CONTROL-NOEXEC'}),
            node, 268435456, 3, '[0]', 3, B64(MANIFEST), B64(None), encoded]


HARNESS_BLOB = (ROOT / 'pilot-test-harness.json.z').read_bytes()
HARNESS_SHA = SHA(HARNESS_BLOB)
if HARNESS_SHA != SEAL['auxiliary_test_harness']['archive_sha256']:
    raise ValueError('auxiliary harness differs from exclusive freeze')
HARNESS_PROGRAM = repair.REMOTE_COMMON + r'''
contract=json.loads(base64.b64decode(sys.argv[3])); node=sys.argv[2]
guard=peer_identity(contract,node,True,'auxiliary-harness-staging')
blob=sys.stdin.buffer.read(512*1024+1)
if len(blob)>512*1024 or sha(blob)!=sys.argv[1]:raise ValueError('auxiliary harness transport mismatch')
packet=json.loads(unpack(blob,1024*1024)); root=pathlib.Path('/tmp/omegavps-elastic08-harness-'+sys.argv[1][:20])
if root.is_symlink():raise ValueError('auxiliary harness symlink')
if set(packet['files'])!={'test_source08_part_a.py','test_source08_part_b.py'} or set(packet['files'])!=set(packet['sha256']):raise ValueError('auxiliary harness manifest differs')
decoded={}
for name,encoded in packet['files'].items():
 data=base64.b64decode(encoded,validate=True)
 if sha(data)!=packet['sha256'][name]:raise ValueError('auxiliary harness source mismatch')
 decoded[name]=data
if root.exists():
 for name,data in decoded.items():
  p=root/name
  if p.is_symlink() or not p.is_file() or p.read_bytes()!=data:raise ValueError('immutable auxiliary harness conflict')
else:
 guard=peer_identity(contract,node,True,'auxiliary-harness-staging')
 root.mkdir(mode=0o700)
 for name,data in decoded.items():
  with (root/name).open('xb') as stream:stream.write(data)
for name,want in packet['sha256'].items():
 if sha((root/name).read_bytes())!=want:raise ValueError('auxiliary harness verification failed')
output({'node':identity(),**guard,'harness_sha256':sys.argv[1],'root':str(root),'files':packet['sha256'],'verified':True})
'''
PROGRAMS[SHA(HARNESS_PROGRAM.encode())] = 'AUXILIARY_HARNESS_VERIFY_OR_STAGE'


WITNESS = repair.REMOTE_COMMON + r'''
guard=peer_identity(json.loads(base64.b64decode(sys.argv[3])),sys.argv[4],True,'control-witness')
root=pathlib.Path(sys.argv[1]); expected=json.loads(base64.b64decode(sys.argv[2]))
exists=root.exists()
if exists:verify(root,expected)
names=['elastic-ELASTIC08-P01-CONTROL-NOEXEC'+suffix for suffix in ('.started','.log','.terminal.json')]
markers={name:(root/'verification-results'/name).exists() for name in names}
output({'node':identity(),**guard,'source_exists':exists,'source_verified':exists,'control_markers':markers})
'''


def negative_controls(preflights):
    peer = next((record for record in preflights
                 if record['status'] == 'IDENTITY_PROVEN_RESOURCE_SAMPLE_ONLY'), None)
    if peer is None:
        raise ValueError('no authenticated distinct peer for negative live controls')
    target = repair.Target(**peer['target'])
    observed = peer['observation']
    node = observed['node']
    valid = {'controller': ADAPTER.head_runtime,
             'peer': observed['runtime_identity'], 'node': node}
    before = ADAPTER.call(target, WITNESS,
        [ARCHIVE.remote_root, B64(MANIFEST), B64(valid), node], timeout=12)
    write('controls-witness-before.json', before)
    changed = copy.deepcopy(valid)
    changed['peer']['namespaces']['mnt'] += 1
    changed['peer']['sha256'] = repair.runtime_digest({
        'boot_id': changed['peer']['boot_id'], 'namespaces': changed['peer']['namespaces']})
    unknown = dict(valid, controller=None)
    wrong_node = dict(valid, node='ELASTIC08-P01-UNRECOGNIZED-NODE')
    count = 0
    for label, contract, expected in [
        ('UNKNOWN_CONTROLLER', unknown, 'runtime identity unknown: invalid fingerprint'),
        ('CHANGED_PEER_RUNTIME', changed, 'runtime identity changed before write'),
        ('CHANGED_NODE', wrong_node, 'runtime identity changed before write'),
    ]:
        for phase in ('INSPECT', 'STAGE', 'EXECUTE'):
            budget()
            program = getattr(repair, phase)
            try:
                result = ADAPTER.call(target, program, args_for(phase, contract, node),
                                      data=b'', timeout=12)
            except repair.SSHOperationError as error:
                passed = error.returncode == 1 and expected in error.stderr.decode(errors='replace')
                journal('negative-controls.jsonl', {
                    'kind': 'ACTUAL_PEER_SSH_CONTRACT_DENIAL', 'control': label,
                    'phase': phase, 'target': peer['target'], 'at_utc': NOW(),
                    'operation': CONTEXT.last_operation,
                    'passed': passed, 'expected_reason': expected,
                    'contract': contract, 'error': repair.exception_evidence(error)})
                if not passed:
                    raise RuntimeError('unexpected peer control failure: ' + label + '/' + phase) from error
            else:
                raise RuntimeError('negative peer identity contract accepted: ' + label + '/' + phase)
            count += 1
    # Real controller runtime, not a simulated same-head assertion on a peer.
    head_contract = {'controller': ADAPTER.head_runtime,
                     'peer': ADAPTER.head_runtime, 'node': platform.node()}
    for phase in ('INSPECT', 'STAGE', 'EXECUTE'):
        budget()
        operation = next_operation()
        CONTEXT.operation = operation
        try:
            repair.bounded_process([sys.executable, '-B', '-c', getattr(repair, phase),
                                    *map(str, args_for(phase, head_contract, platform.node()))],
                                   data=b'', timeout=8)
        except repair.SSHOperationError as error:
            expected = 'same controller kernel boot'
            passed = error.returncode == 1 and expected in error.stderr.decode(errors='replace')
            journal('negative-controls.jsonl', {
                'kind': 'ACTUAL_CONTROLLER_LOCAL_DENIAL_NO_TASK_EXECUTION',
                'control': 'REAL_CONTROLLER_KERNEL', 'phase': phase,
                'operation': operation, 'at_utc': NOW(), 'passed': passed,
                'expected_reason': expected, 'error': repair.exception_evidence(error)})
            if not passed:
                raise RuntimeError('unexpected local head control failure: ' + phase) from error
        else:
            raise RuntimeError('negative actual head guard accepted: ' + phase)
        finally:
            CONTEXT.operation = None
        count += 1
    after = ADAPTER.call(target, WITNESS,
        [ARCHIVE.remote_root, B64(MANIFEST), B64(valid), node], timeout=12)
    write('controls-witness-after.json', after)
    if before != after or any(after['control_markers'].values()):
        raise RuntimeError('negative controls changed source/markers or peer runtime')
    write('controls-summary.json', {
        'schema': 1, 'passed': True, 'actual_peer_ssh_denials': 9,
        'actual_controller_local_denials': 3, 'negative_count': count,
        'task_executions_on_controller': 0, 'peer': peer['target'],
        'source_and_control_marker_witnesses_equal': True,
        'unknown_and_changed_contracts_are_deliberate_controls': True,
        'actual_peer_is_head_claim': False,
        'prewrite_evidence': 'Exact frozen program rejected at its initial identity guard; same source/control-marker witness before and after.',
    })


def main():
    rows = registry()
    write('registry-initial.json', {'at_utc': NOW(), 'targets': rows})
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
        preflights = list(pool.map(preflight, rows))
    write('preflight-summary.json', {
        'registered': len(rows),
        'identity_proven': sum(r['status'] == 'IDENTITY_PROVEN_RESOURCE_SAMPLE_ONLY' for r in preflights),
        'failed': sum(r['status'] == 'INSPECTION_FAILED' for r in preflights),
        'no_scheduler_capacity_admission_from_preflight': True,
        'elapsed_seconds': time.monotonic() - BEGAN,
    })
    budget()
    negative_controls(preflights)
    budget()
    actual_execute = ADAPTER.execute

    def traced_execute(target, lease):
        try:
            observed = ADAPTER.observations()[target.name]
            contract = ADAPTER.identity_contract(observed['runtime_identity'], observed['node'])
            args = [HARNESS_SHA, observed['node'], contract]
            before = ADAPTER.call(target, HARNESS_PROGRAM, args, data=HARNESS_BLOB, timeout=15)
            journal('auxiliary-harness.jsonl', {'phase': 'BEFORE_EXECUTE',
                    'task_id': lease['task_id'], 'target': {'name': target.name, 'host': target.host},
                    'observation': before})
            receipt = actual_execute(target, lease)
            after = ADAPTER.call(target, HARNESS_PROGRAM, args, data=HARNESS_BLOB, timeout=15)
            journal('auxiliary-harness.jsonl', {'phase': 'AFTER_EXECUTE',
                    'task_id': lease['task_id'], 'target': {'name': target.name, 'host': target.host},
                    'observation': after})
            if before != after or before.get('verified') is not True:
                raise ValueError('auxiliary harness or runtime changed during execution')
            return receipt
        except Exception as error:
            with LOCK:
                write('execute-error-' + lease['task_id'] + '.json', {
                    'at_utc': NOW(), 'target': {'name': target.name, 'host': target.host},
                    'task_id': lease['task_id'], 'error': repair.exception_evidence(error),
                    'traceback': traceback.format_exc()})
            raise

    ADAPTER.execute = traced_execute
    positive_started = NOW()
    with repair.HeadFence(OUT / 'checkpoint.json'):
        scheduler = repair.ElasticScheduler(OUT / 'checkpoint.json', registry, ADAPTER,
            repair.Limits(2000, 536870912, max_parallel=2, max_workers=20),
            registry_ttl_seconds=300, stop_on_uncertain=True)
        scheduler.submit(TASKS)
        driver = repair.Driver(scheduler, ADAPTER)
        snapshot = driver.run(deadline_seconds=120, poll_seconds=0.25)
        result = {
            'schema': 1, 'started_utc': STARTED, 'positive_started_utc': positive_started,
            'finished_utc': NOW(), 'cohort_id': SEAL['cohort_id'],
            'archive_sha256': ARCHIVE.sha256, 'source_count': len(ARCHIVE.files),
            'format_oracle_sha256': MASTER['format_oracle_sha256'],
            'exclusive_candidate_sha256': SHA(SEAL_BYTES),
            'all_succeeded': all(v['state'] == 'SUCCEEDED' for v in snapshot['tasks'].values()),
            'tasks': {k: {'state': v['state'], 'attempts': v['attempts'],
                          'completion': v.get('completion')} for k, v in snapshot['tasks'].items()},
            'workers': snapshot['workers'], 'inspections': ADAPTER.observations(),
            'inspection_failures': driver.inspection_failures,
            'discovery_error': driver.discovery_error,
            'controller_runtime_identity': ADAPTER.head_runtime,
            'controller': {'hostname': platform.node(), 'pid': os.getpid()},
            'registry_observation_count': REGISTRY_COUNT,
            'source_files': ARCHIVE.files, 'bounds': SEAL['bounds'],
            'source_policy': 'Closed source08 unchanged; initial and final complete source manifests bound in actual receipts.',
            'resource_policy': 'Frozen visible-cgroup admission unchanged; eligibility separate from runtime identity.',
            'cleanup_scope': 'runner_process_group',
            'descendant_containment': 'NOT_ESTABLISHED', 'exactly_once_external': False,
            'dedicated_cpu_or_memory': 'NOT_ESTABLISHED',
            'application_build_or_system_root_checks_claim': False,
        }
        write('result.json', result)
    print(json.dumps({'event': 'ELASTIC08_PILOT_FINISHED',
                      'all_succeeded': result['all_succeeded'], 'tasks': result['tasks']}), flush=True)
    return 0 if result['all_succeeded'] else 2


try:
    raise SystemExit(main())
except Exception as error:
    write('controller-exception.json', {
        'at_utc': NOW(), 'error': repair.exception_evidence(error),
        'traceback': traceback.format_exc()})
    raise
