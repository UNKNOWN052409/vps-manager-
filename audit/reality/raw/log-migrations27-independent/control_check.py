#!/usr/bin/env python3
"""R27 bounded supplementary controls; correct zero-test unittest exit semantics."""
import base64
import hashlib
import inspect
import json
import os
from pathlib import Path
import platform
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest
import zlib

stage = Path(__file__).resolve().parent
sha = lambda b: hashlib.sha256(b).hexdigest()
plan_bytes = (stage / 'plan.json').read_bytes()
plan = json.loads(plan_bytes)
packet_bytes = (stage / 'source-packet.json.z').read_bytes()
assert sha(packet_bytes) == plan['source_packet_sha256']
packet = json.loads(zlib.decompress(packet_bytes))
os.sched_setaffinity(0, sorted(os.sched_getaffinity(0))[:2])
main_path = Path(inspect.getfile(unittest.TestProgram))
run_tests_source = inspect.getsource(unittest.TestProgram.runTests)
result = dict(schema=1, task='R27-MIGRATION-INDEPENDENT', purpose='Supplementary fail-closed controls with exact zero-test exit semantics; no full-discovery rerun',
              host=platform.node(), python=sys.version, cpu_affinity=sorted(os.sched_getaffinity(0)),
              observer_sha256=sha(Path(__file__).read_bytes()), plan_sha256=sha(plan_bytes),
              packet_sha256=sha(packet_bytes), max_concurrent_jobs=1,
              unittest_program=dict(path=str(main_path), sha256=sha(main_path.read_bytes()), runTests_source=run_tests_source,
                                    no_tests_exit_code=unittest.TestProgram.runTests.__globals__.get('_NO_TESTS_EXITCODE')),
              controls={})
expected_exit = unittest.TestProgram.runTests.__globals__.get('_NO_TESTS_EXITCODE')
assert isinstance(expected_exit, int) and expected_exit != 0
with tempfile.TemporaryDirectory(prefix='r27-controls-') as disposable:
    base = Path(disposable)
    result['temporary_root'] = str(base)
    for name in ('missing-go', 'missing-helper'):
        root = base / name / 'source'
        temp = base / name / 'tmp'
        root.mkdir(parents=True)
        temp.mkdir()
        files = dict(packet['after'])
        for helper in ('_migrate_internal_log.py', '_migrate_log_srv.py'):
            if name != 'missing-helper' or helper != '_migrate_internal_log.py':
                files[helper] = packet['common'][helper]
        original = {}
        for rel, encoded in files.items():
            target = root / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            data = base64.b64decode(encoded, validate=True)
            target.write_bytes(data)
            original[rel] = dict(bytes=len(data), sha256=sha(data))
        env = dict(os.environ, TMPDIR=str(temp), GOMAXPROCS='2', GOFLAGS='-p=2',
                   OMP_NUM_THREADS='2', OPENBLAS_NUM_THREADS='2', PYTHONDONTWRITEBYTECODE='1')
        if name == 'missing-go':
            empty = base / name / 'empty-path'
            empty.mkdir()
            env['PATH'] = str(empty)
        argv = [sys.executable, '-m', 'unittest', 'discover', '-s', 'scripts/reality', '-p', 'test_log_migrations.py', '-v']
        started = time.monotonic()
        proc = subprocess.Popen(argv, cwd=root, env=env, stdin=subprocess.DEVNULL,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
        timed_out = False
        try:
            stdout_bytes, stderr_bytes = proc.communicate(timeout=30)
        except subprocess.TimeoutExpired:
            timed_out = True
            os.killpg(proc.pid, signal.SIGKILL)
            stdout_bytes, stderr_bytes = proc.communicate(timeout=2)
        stdout, stderr = stdout_bytes.decode(), stderr_bytes.decode()
        try:
            os.killpg(proc.pid, 0)
            group_gone = False
        except ProcessLookupError:
            group_gone = True
        final = {p:dict(bytes=(root / p).stat().st_size, sha256=sha((root / p).read_bytes())) for p in files}
        required = 'Go compiler is required' if name == 'missing-go' else 'required migration helper is missing'
        checks = dict(expected_nonzero_exit=proc.returncode == expected_exit,
                      module_setup_error='setUpModule (test_log_migrations) ... ERROR' in stderr,
                      zero_tests_executed='Ran 0 tests in ' in stderr,
                      exactly_one_fixture_error='FAILED (errors=1)' in stderr,
                      required_diagnostic=required in stderr,
                      no_skip='skipped' not in stderr.lower(),
                      source_unchanged=original == final, timeout_bound_met=not timed_out,
                      process_group_gone=group_gone, no_r22_temp=list(temp.rglob('r22-log-*')) == [])
        result['controls'][name] = dict(argv=argv, exit_code=proc.returncode, expected_exit=expected_exit,
            stdout=stdout, stderr=stderr, stdout_sha256=sha(stdout_bytes), stderr_sha256=sha(stderr_bytes),
            tests_run=0, test_roots_executed=0, module_fixture_errors=1, skipped=0,
            source_initial=original, source_final=final, seconds=time.monotonic()-started,
            checks=checks, accepted=all(checks.values()))
result['temporary_root_removed'] = not os.path.lexists(result['temporary_root'])
result['all_expected'] = result['temporary_root_removed'] and all(c['accepted'] for c in result['controls'].values())
print('R27_CONTROL_RESULT_Z ' + base64.b64encode(zlib.compress(json.dumps(result,separators=(',',':')).encode())).decode(), flush=True)
raise SystemExit(0 if result['all_expected'] else 2)
