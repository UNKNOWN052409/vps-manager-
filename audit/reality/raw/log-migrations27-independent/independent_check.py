#!/usr/bin/env python3
"""R27 independent native unittest observer; never imports the R22 runner."""
import ast
import base64
import ctypes
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import traceback
import zlib

STAGE = Path(__file__).resolve().parent
sha = lambda b: hashlib.sha256(b).hexdigest()
PLAN_BYTES = (STAGE / 'plan.json').read_bytes()
PLAN = json.loads(PLAN_BYTES)
PACKET_BYTES = (STAGE / 'source-packet.json.z').read_bytes()
assert sha(PACKET_BYTES) == PLAN['source_packet_sha256']
PACKET = json.loads(zlib.decompress(PACKET_BYTES))
ALLOWED_CPUS = sorted(os.sched_getaffinity(0))
os.sched_setaffinity(0, ALLOWED_CPUS[:2])
try:
    SUBREAPER = ctypes.CDLL(None, use_errno=True).prctl(36, 1, 0, 0, 0) == 0
except Exception:
    SUBREAPER = False


def emit(event, **fields):
    print('R27_PROGRESS ' + json.dumps(dict(event=event, **fields), separators=(',', ':')), flush=True)


def source_map(root, members):
    return {p: {'bytes': (root / p).stat().st_size, 'sha256': sha((root / p).read_bytes())}
            for p in sorted(members)}


def write_members(root, members):
    for rel, encoded in members.items():
        target = (root / rel).resolve()
        assert target.is_relative_to(root.resolve()) and target != root.resolve()
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(base64.b64decode(encoded, validate=True))


def native_outcomes(stderr):
    starts = list(re.finditer(r'^([\w.]+) \((test_[\w.]+)\) \.\.\. ', stderr, re.M))
    roots = []
    for i, match in enumerate(starts):
        segment = stderr[match.end():starts[i + 1].start() if i + 1 < len(starts) else len(stderr)]
        statuses = re.findall(r'^(ok|ERROR|FAIL|skipped[^\n]*|expected failure|unexpected success)\s*$', segment, re.M)
        roots.append(dict(id=match.group(2), result=statuses[-1] if statuses else 'UNPARSED'))
    counts = dict(total=len(roots), unique=len({r['id'] for r in roots}),
                  passed=sum(r['result'] == 'ok' for r in roots),
                  failed=sum(r['result'] == 'FAIL' for r in roots),
                  errors=sum(r['result'] == 'ERROR' for r in roots),
                  skipped=sum(r['result'].startswith('skipped') for r in roots),
                  unparsed=sum(r['result'] == 'UNPARSED' for r in roots))
    summary = re.findall(r'^Ran (\d+) tests? in ([0-9.]+)s$', stderr, re.M)
    counts['summary_tests_run'] = int(summary[-1][0]) if len(summary) == 1 else None
    counts['summary_seconds'] = float(summary[-1][1]) if len(summary) == 1 else None
    return dict(roots=roots, counts=counts,
                fixture_errors=re.findall(r'^(setUpModule|tearDownModule) \(([^)]+)\) \.\.\. ERROR$', stderr, re.M),
                error_summaries=re.findall(r'^(?:FileNotFoundError|TypeError|RuntimeError):.*$', stderr, re.M),
                summary_tail=stderr[-220:])


def group_exists(pgid):
    try:
        os.killpg(pgid, 0)
        return True
    except ProcessLookupError:
        return False


def owned_children():
    return [int(p) for p in Path('/proc/self/task/%s/children' % os.getpid()).read_text().split()]


def run_native(name, argv, root, tmpdir, env, timeout):
    outpath, errpath = root.parent / (name + '-stdout.txt'), root.parent / (name + '-stderr.txt')
    observed_dirs = set()
    started = time.monotonic()
    started_utc = time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())
    timed_out = limit_exceeded = False
    with outpath.open('wb') as stdout, errpath.open('wb') as stderr:
        proc = subprocess.Popen(argv, cwd=root, env=env, stdin=subprocess.DEVNULL,
                                stdout=stdout, stderr=stderr, start_new_session=True)
        while proc.poll() is None:
            observed_dirs.update(str(p) for p in tmpdir.glob('r22-log-*'))
            timed_out = time.monotonic() - started > timeout
            limit_exceeded = outpath.stat().st_size + errpath.stat().st_size > PLAN['max_output_bytes_per_command']
            if timed_out or limit_exceeded:
                break
            time.sleep(0.05)
        if proc.poll() is None:
            os.killpg(proc.pid, signal.SIGTERM)
            try:
                proc.wait(timeout=1)
            except subprocess.TimeoutExpired:
                os.killpg(proc.pid, signal.SIGKILL)
                proc.wait(timeout=2)
        else:
            proc.wait()
    lingering_group = group_exists(proc.pid)
    if lingering_group:
        os.killpg(proc.pid, signal.SIGKILL)
    adopted = owned_children()
    for pid in adopted:
        try:
            os.kill(pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
    reaped = []
    deadline = time.monotonic() + 2
    while time.monotonic() < deadline:
        try:
            pid, status = os.waitpid(-1, os.WNOHANG)
        except ChildProcessError:
            break
        if pid:
            reaped.append(dict(pid=pid, status=status))
        elif not owned_children():
            break
        else:
            time.sleep(0.02)
    outbytes, errbytes = outpath.read_bytes(), errpath.read_bytes()
    stdout, stderr = outbytes.decode('utf-8', errors='replace'), errbytes.decode('utf-8', errors='replace')
    markers = [json.loads(line[len('R22_DISCOVERY_EVIDENCE '):]) for line in stdout.splitlines()
               if line.startswith('R22_DISCOVERY_EVIDENCE ')]
    evidence = markers[0] if len(markers) == 1 else None
    fixture_paths = []
    if evidence:
        fixture_paths = [str(Path(f['before_compile']['argv'][-1]).parent) for f in evidence['fixtures']]
    observed_dirs.update(str(p) for p in tmpdir.glob('r22-log-*'))
    leftover = [str(p) for p in tmpdir.rglob('r22-log-*')]
    result = dict(name=name, argv=argv, started_utc=started_utc,
                  seconds=time.monotonic() - started, timeout_seconds=timeout,
                  exit_code=proc.returncode, timed_out=timed_out, output_limit_exceeded=limit_exceeded,
                  stdout=stdout, stderr=stderr,
                  stdout_sha256=sha(outbytes), stderr_sha256=sha(errbytes),
                  stdout_bytes=len(outbytes), stderr_bytes=len(errbytes),
                  output_complete=not timed_out and not limit_exceeded,
                  outcomes=native_outcomes(stderr), property_evidence=evidence,
                  cleanup=dict(leader_reaped=proc.poll() is not None, process_group_gone=not group_exists(proc.pid),
                               lingering_group_after_exit=lingering_group, adopted_children=adopted,
                               adopted_reaped=reaped, remaining_children=owned_children(),
                               private_tmpdir=str(tmpdir), observed_r22_directories=[dict(path=p, exists_after=os.path.lexists(p)) for p in sorted(observed_dirs)],
                               fixture_directories=[dict(path=p, exists_after=os.path.lexists(p), seen_live=p in observed_dirs) for p in fixture_paths],
                               r22_leftovers_after=leftover))
    emit('native_command_finished', name=name, exit_code=result['exit_code'],
         counts=result['outcomes']['counts'], seconds=result['seconds'],
         observed_r22_directories=len(observed_dirs), r22_leftovers=len(leftover))
    return result


def find_binary(name, expected):
    candidates = [expected['path']]
    candidates.extend(str(p) for p in Path.home().glob('.cache/codex-*/**/bin/' + name))
    system = shutil.which(name)
    if system:
        candidates.append(system)
    candidates = list(dict.fromkeys(candidates))
    available = [Path(p) for p in candidates if Path(p).is_file() and os.access(p, os.X_OK)]
    if not available:
        raise RuntimeError(name + ' prerequisite unavailable; no download performed')
    for p in available:
        if sha(p.read_bytes()) == expected['sha256']:
            return p.resolve()
    return available[0].resolve()


def verify_fixture_evidence(evidence):
    rows = []
    for fixture in evidence['fixtures']:
        runtime = fixture['run']
        combined = runtime['stdout'] + runtime['stderr']
        fatal = fixture['name'].startswith('server_fatal')
        before, after = fixture['before_compile'], fixture['after_compile']
        row = dict(name=fixture['name'], helper=fixture['helper'], fatal=fatal,
                   input_hash_matches=sha(fixture['input_go'].encode()) == fixture['input_sha256'],
                   transformed_hash_matches=sha(fixture['transformed_go'].encode()) == fixture['transformed_sha256'],
                   input_compile_exit=before['exit_code'], transformed_compile_exit=after['exit_code'],
                   real_compile_commands=before['argv'][0] == evidence['go_path'] == after['argv'][0] and before['argv'][1] == after['argv'][1] == 'build',
                   runtime_exit=runtime['exit_code'], argument_once=combined.count('ARG_ONCE') == 1 if fatal else None,
                   no_later_statement='AFTER_FATAL' not in combined if fatal else None,
                   no_defer='DEFER_RAN' not in combined if fatal else None,
                   fatal_message='fatal value=37' in combined if fatal else None,
                   adapter=fixture['transform']['adapter'],
                   raw_transformed_unchanged=fixture['raw_transformed_go'] == fixture['transformed_go'])
        row['valid'] = (row['input_hash_matches'] and row['transformed_hash_matches'] and row['real_compile_commands']
                        and before['exit_code'] == after['exit_code'] == 0 and runtime['exit_code'] == (1 if fatal else 0)
                        and (not fatal or all(row[k] for k in ('argument_once', 'no_later_statement', 'no_defer', 'fatal_message')))
                        and row['raw_transformed_unchanged'] and row['adapter'] == 'normal guarded module import')
        rows.append(row)
    return rows


RESULT = dict(schema=1, task=PLAN['id'], independence='Native subprocess CLI plus external source/output/temp observations; R22 packet_worker and runner never imported or invoked.',
              host=platform.node(), python=dict(executable=sys.executable, version=sys.version),
              started_utc=time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()),
              source_packet_sha256=sha(PACKET_BYTES), plan_sha256=sha(PLAN_BYTES),
              observer_sha256=sha(Path(__file__).read_bytes()), max_concurrent_jobs=1,
              cpu_affinity_before=ALLOWED_CPUS, cpu_affinity_enforced=sorted(os.sched_getaffinity(0)),
              subreaper_enabled=SUBREAPER, conditions={})
try:
    GO = find_binary('go', PLAN['expected_go'])
    NODE = find_binary('node', dict(path=PLAN['expected_node']['path'], sha256=PLAN['expected_node']['binary_sha256']))
    env = dict(os.environ, PATH=str(GO.parent) + os.pathsep + str(NODE.parent) + os.pathsep + os.environ.get('PATH', ''),
               GOMAXPROCS='2', GOFLAGS='-p=2', GOWORK='off', GO111MODULE='off',
               OMP_NUM_THREADS='2', OPENBLAS_NUM_THREADS='2', MKL_NUM_THREADS='2',
               PYTHONDONTWRITEBYTECODE='1', PYTHONHASHSEED='0')
    RESULT['runtime'] = {}
    for name, binary, argv in [('go', GO, ['version']), ('node', NODE, ['--version'])]:
        probe = subprocess.run([str(binary)] + argv, env=env, capture_output=True, text=True, timeout=15, check=True)
        RESULT['runtime'][name] = dict(path=str(binary), sha256=sha(binary.read_bytes()), stdout=probe.stdout, stderr=probe.stderr, exit_code=probe.returncode)
    RESULT['environment_limits'] = {k: env[k] for k in ('GOMAXPROCS', 'GOFLAGS', 'OMP_NUM_THREADS', 'OPENBLAS_NUM_THREADS', 'MKL_NUM_THREADS')}
    before_tree = ast.parse(base64.b64decode(PACKET['before']['scripts/reality/test_log_migrations.py']))
    after_tree = ast.parse(base64.b64decode(PACKET['after']['scripts/reality/test_log_migrations.py']))
    before_class = next(n for n in before_tree.body if isinstance(n, ast.ClassDef) and n.name == 'LogMigrationProperties')
    after_class = next(n for n in after_tree.body if isinstance(n, ast.ClassDef) and n.name == 'LogMigrationProperties')
    RESULT['test_class_ast_identical'] = ast.dump(before_class) == ast.dump(after_class)
    RESULT['migration_declared_root_methods'] = sorted(n.name for n in after_class.body if isinstance(n, ast.FunctionDef) and n.name.startswith('test_'))
    RESULT['skip_decorators'] = [ast.unparse(d) for n in ast.walk(after_tree) if isinstance(n, (ast.FunctionDef, ast.ClassDef)) for d in n.decorator_list if 'skip' in ast.unparse(d).lower() or 'expectedFailure' in ast.unparse(d)]
    emit('runtime_ready', host=RESULT['host'], cpu_affinity=RESULT['cpu_affinity_enforced'], go=RESULT['runtime']['go'], node=RESULT['runtime']['node'])
    with tempfile.TemporaryDirectory(prefix='r27-independent-') as disposable:
        disposable_root = Path(disposable)
        RESULT['disposable_root'] = str(disposable_root)
        for condition, member in [('red', 'before'), ('green', 'after')]:
            base = disposable_root / condition
            root, tmpdir = base / 'source', base / 'tmp'
            root.mkdir(parents=True)
            tmpdir.mkdir()
            members = dict(PACKET['common'], **PACKET[member])
            write_members(root, members)
            initial = source_map(root, members)
            assert initial == PLAN['source_maps'][condition]
            event = run_native(condition, PLAN['discovery_argv'], root, tmpdir, dict(env, TMPDIR=str(tmpdir)), PLAN['timeout_seconds_per_discovery'])
            final = source_map(root, members)
            event['source'] = dict(initial=initial, final=final, unchanged=initial == final, members=len(members))
            counts, roots = event['outcomes']['counts'], event['outcomes']['roots']
            migration = [r for r in roots if r['id'].startswith('test_log_migrations.')]
            event['exact_root_set_matches_retained'] = sorted(r['id'] for r in roots) == sorted(PLAN['expected_root_ids'])
            event['migration_roots'] = migration
            event['acceptance_checks'] = dict(command_complete=event['output_complete'], expected_exit=event['exit_code'] == (1 if condition == 'red' else 0),
                exact_denominator=counts['total'] == counts['unique'] == counts['summary_tests_run'] == len(PLAN['expected_root_ids']),
                all_outcomes_parsed=counts['unparsed'] == 0, zero_skips=counts['skipped'] == 0,
                exact_root_set=event['exact_root_set_matches_retained'], source_unchanged=initial == final,
                exact_results=counts['failed'] == 0 and counts['errors'] == (10 if condition == 'red' else 0) and counts['passed'] == (365 if condition == 'red' else 375),
                migration_results=len(migration) == 10 and all(r['result'] == ('ERROR' if condition == 'red' else 'ok') for r in migration),
                owned_processes_gone=event['cleanup']['process_group_gone'] and not event['cleanup']['remaining_children'],
                no_r22_temp_leftovers=not event['cleanup']['r22_leftovers_after'])
            if condition == 'green':
                evidence = event['property_evidence']
                assert evidence is not None
                event['fixture_recomputation'] = verify_fixture_evidence(evidence)
                event['acceptance_checks'].update(
                    exact_fixture_counts=len(event['fixture_recomputation']) == 9 and sum(r['fatal'] for r in event['fixture_recomputation']) == 4,
                    all_compiler_runtime_receipts_valid=all(r['valid'] for r in event['fixture_recomputation']),
                    compiler_identity=evidence['go_sha256'] == RESULT['runtime']['go']['sha256'] and evidence['go_version']['exit_code'] == 0,
                    property_identity=evidence['test_sha256'] == initial['scripts/reality/test_log_migrations.py']['sha256'],
                    helper_identities=all(initial[p]['sha256'] == h for p, h in evidence['helper_sha256'].items()),
                    every_fixture_dir_seen_live=len(event['cleanup']['fixture_directories']) == 9 and all(p['seen_live'] and not p['exists_after'] for p in event['cleanup']['fixture_directories']),
                    discovery_temp_seen_and_removed=any(Path(p['path']).name.startswith('r22-log-discovery-') and not p['exists_after'] for p in event['cleanup']['observed_r22_directories']))
            event['accepted'] = all(event['acceptance_checks'].values())
            RESULT['conditions'][condition] = event
        python3 = shutil.which('python3')
        for name in ('missing-go', 'missing-helper'):
            base = disposable_root / name
            root, tmpdir = base / 'source', base / 'tmp'
            root.mkdir(parents=True)
            tmpdir.mkdir()
            members = dict(PACKET['after'])
            for helper in ('_migrate_internal_log.py', '_migrate_log_srv.py'):
                if name != 'missing-helper' or helper != '_migrate_internal_log.py':
                    members[helper] = PACKET['common'][helper]
            write_members(root, members)
            control_env = dict(env, TMPDIR=str(tmpdir))
            if name == 'missing-go':
                no_path = base / 'empty-path'
                no_path.mkdir()
                control_env['PATH'] = str(no_path)
            argv = [python3, '-m', 'unittest', 'discover', '-s', 'scripts/reality', '-p', 'test_log_migrations.py', '-v']
            event = run_native(name, argv, root, tmpdir, control_env, PLAN['timeout_seconds_per_control'])
            diagnostic = 'Go compiler is required' if name == 'missing-go' else 'required migration helper is missing'
            event['accepted'] = (event['exit_code'] == 1 and event['output_complete'] and diagnostic in event['stderr']
                                 and event['outcomes']['counts']['summary_tests_run'] == 0
                                 and 'FAILED (errors=1)' in event['stderr'] and 'skipped' not in event['stderr']
                                 and event['cleanup']['process_group_gone'] and not event['cleanup']['r22_leftovers_after'])
            RESULT['conditions'][name] = event
    RESULT['disposable_root_removed'] = not os.path.lexists(RESULT['disposable_root'])
    RESULT['runtime_hashes_unchanged'] = all(sha(Path(r['path']).read_bytes()) == r['sha256'] for r in RESULT['runtime'].values())
    RESULT['all_expected'] = (all(e['accepted'] for e in RESULT['conditions'].values()) and RESULT['disposable_root_removed']
                              and RESULT['runtime_hashes_unchanged'] and RESULT['test_class_ast_identical']
                              and not RESULT['skip_decorators'] and len(RESULT['cpu_affinity_enforced']) <= 2)
except BaseException as exc:
    RESULT['setup_or_observer_error'] = dict(type=type(exc).__name__, message=str(exc), traceback=traceback.format_exc())
    RESULT['all_expected'] = False
RESULT['finished_utc'] = time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())
packed = zlib.compress(json.dumps(RESULT, separators=(',', ':')).encode())
print('R27_RESULT_Z ' + base64.b64encode(packed).decode(), flush=True)
raise SystemExit(0 if RESULT['all_expected'] else 2)
