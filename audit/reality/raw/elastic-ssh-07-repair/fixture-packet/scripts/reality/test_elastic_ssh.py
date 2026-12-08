"""Scheduler fixtures plus actual embedded inspection/staging/lifecycle programs.

These tests do not attest live SSH, physical machines or application integration.
Master runs them in an immutable offload packet; this authoring lane runs none.
Procfs/cgroup fixtures are hermetic. Lifecycle children/slots use temporary paths.
Ordinary process-group probes do not attest detached-descendant containment.
"""
import base64
from contextlib import redirect_stdout
import copy
from dataclasses import asdict
import io
import json
import os
from pathlib import Path
import pathlib
import platform
import posixpath
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest import mock
import zlib

try:
    import elastic_ssh as adapter_module
    from elastic_ssh import Archive, Driver, HeadFence, SSHAdapter, canonical, digest
    from elastic_scheduler import Capacity, ElasticScheduler, Limits, Target, Task
    from packet_worker import canonical_job_sha256, receipt_binding, test_counts
except ModuleNotFoundError:
    from scripts.reality import elastic_ssh as adapter_module
    from scripts.reality.elastic_ssh import Archive, Driver, HeadFence, SSHAdapter, canonical, digest
    from scripts.reality.elastic_scheduler import Capacity, ElasticScheduler, Limits, Target, Task
    from scripts.reality.packet_worker import canonical_job_sha256, receipt_binding, test_counts


MB = 1024**2
SUFFIX = adapter_module.distribution.SUFFIX


def peer(name):
    return {'name': name, 'host': name + SUFFIX}


def provenance():
    return {'schema': 1, 'basis': 'visible_cgroup_bounds', 'ancestor_coverage': 'UNKNOWN',
            'effective_capacity': 'UNKNOWN', 'dedicated_capacity': 'NOT_ESTABLISHED',
            'cpu': {'mapping_status': 'resolved', 'visible_reads_complete': True},
            'memory': {'mapping_status': 'resolved', 'visible_reads_complete': True}}


NAMESPACE_NAMES = ('mnt', 'pid', 'uts', 'net', 'ipc', 'user', 'cgroup')


def runtime_fixture(label='peer', offset=100):
    boot = digest(label.encode())[:32]
    boot = '-'.join((boot[:8], boot[8:12], boot[12:16], boot[16:20], boot[20:]))
    value = {'boot_id': boot, 'namespaces': {n: offset + i for i, n in enumerate(NAMESPACE_NAMES)}}
    return {'schema': 1, **value, 'sha256': digest(canonical(value))}


def guard_fixture(runtime=None, node=None):
    return base64.b64encode(canonical({'controller': runtime_fixture('controller', 200),
                                     'peer': runtime, 'node': node})).decode()


class Fixture(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        scripts = Path(adapter_module.__file__).parent
        contents = {
            adapter_module.WORKER: (scripts / 'packet_worker.py').read_bytes(),
            adapter_module.RUNNER: (scripts / 'run_source_job.py').read_bytes(),
            'test_pilot.py': b'import unittest\nclass Pilot(unittest.TestCase):\n def test_one(self): self.assertTrue(True)\n',
        }
        self.source = {k: digest(v) for k, v in contents.items()}
        blob = zlib.compress(canonical({'files': {k: base64.b64encode(v).decode() for k, v in contents.items()},
                                        'sha256': self.source}))
        filename = self.root / 'source.json.z'
        filename.write_bytes(blob)
        self.archive = Archive(filename)
        self.rows = [peer('node-01')]
        self.calls = []
        self.cpu, self.memory = 2000, 512 * MB
        self.inspection_overrides = {}
        self.reply_transform = lambda value: value
        self.task = self.make_task()
        self.adapter = SSHAdapter(self.archive, self.root / 'receipts', registry=lambda: self.rows,
                                  ssh=self.fake_ssh, worker_memory_bytes=512 * MB)

    def make_task(self, task_id='pilot-01', **changes):
        job = {'id': task_id, 'scope': 'fixture only', 'cohort_id': 'elastic-pilot',
               'attempt_id': task_id + '-attempt-01', 'commands': [
                   {'argv': ['python3', '-m', 'unittest', 'test_pilot', '-v'], 'timeout_seconds': 5,
                    'min_tests': 1, 'required_output': [r'(?m)^OK$'], 'forbidden_output': [r'skipped=']}]}
        job['job_sha256'] = canonical_job_sha256(job)
        values = dict(id=task_id, job=job, archive_sha256=self.archive.sha256,
                      source_files=self.source, cpu_millis=1000, memory_bytes=256 * MB,
                      timeout_seconds=90)
        values.update(changes)
        return Task(**values)

    def scheduler(self):
        scheduler = ElasticScheduler(self.root / 'checkpoint.json', lambda: self.rows, self.adapter,
                                     Limits(4000, 1024 * MB, max_parallel=2, max_workers=20),
                                      registry_ttl_seconds=300, stop_on_uncertain=True)
        scheduler.submit([self.task])
        return scheduler

    def receipt(self, node='node-01', task=None, *, tests=1, skipped=0, failed=False):
        task = task or self.task
        job = task.job
        event_command = {'argv': job['commands'][0]['argv'], 'cwd': '.', 'exit_code': 1 if failed else 0,
                         'stdout': '', 'stderr': 'Ran %d test%s in 0.001s\n\n%s\n' % (
                             tests, '' if tests == 1 else 's',
                             'FAILED (failures=1)' if failed else 'OK (skipped=%d)' % skipped if skipped else 'OK')}
        counts = test_counts(job['commands'][0], event_command)
        event_command['test_counts'] = counts
        ok = bool(not failed and counts['valid'] and counts['tests_executed'] >= 1 and not skipped)
        event_command['matches_expectation'] = ok
        source = [{'path': k, 'sha256': v} for k, v in self.source.items()]
        binding = receipt_binding(job)
        packet = {'schema': 1, 'id': job['id'], 'scope': job['scope'], 'node': node,
                  'archive_sha256': self.archive.sha256, 'source': source, 'final_source': copy.deepcopy(source),
                  'commands': [event_command], 'all_expected': ok, **binding}
        finished = {'event': 'validation_finished', 'job': job['id'], 'node': node,
                    'archive_sha256': self.archive.sha256, 'all_expected': ok, **binding}
        return {'validation_finished': finished, 'packet': packet}

    def fake_ssh(self, target, program, args=(), **kwargs):
        self.calls.append((target, program, args, kwargs))
        if program == adapter_module.INSPECT:
            return dict({'node': target.name, 'on_head': False, 'cpu_millis': self.cpu,
                         'memory_bytes': self.memory, 'cpu_ids': [0, 1], 'tools': {'python': '3.12'},
                          'runtime_identity': runtime_fixture(target.name),
                          'head_marker': {'status': 'absent'},
                          'head_identity': {'decision': 'peer', 'basis': 'distinct_kernel_boot_and_bound_namespaces',
                                            'controller_sha256': self.adapter.head_runtime['sha256']},
                         'source_ok': False, 'capacity_provenance': provenance()}, **self.inspection_overrides)
        if program == adapter_module.STAGE:
            self.assertEqual(kwargs['data'], self.archive.blob)
            self.assertEqual(args[2], self.inspection_overrides.get('node', target.name))
            return {'node': target.name, 'on_head': False, 'source_ok': True,
                    'runtime_identity': runtime_fixture(target.name), 'head_marker': {'status': 'absent'},
                    'head_identity': {'decision': 'peer', 'basis': 'distinct_kernel_boot_and_bound_namespaces',
                                      'controller_sha256': self.adapter.head_runtime['sha256']},
                    'archive_sha256': self.archive.sha256}
        if program == adapter_module.EXECUTE:
            return {'node': target.name, 'terminal': 'terminal.json'}
        if program == adapter_module.COLLECT:
            receipt = self.reply_transform(self.receipt(node=target.name))
            packed = zlib.compress(canonical(receipt['packet']))
            return {'node': target.name, 'receipt_b64': base64.b64encode(packed).decode(),
                    'terminal': {'node': target.name, 'wrapper_pid': 1234, 'runner_pid': 1235,
                                 'runner_exit': 0, 'process_group_cleanup_confirmed': True,
                                 'cleanup_scope': 'runner_process_group',
                                 'descendant_containment': 'NOT_ESTABLISHED',
                                 'receipt_bytes': len(packed), 'receipt_sha256': digest(packed),
                                 'event': receipt['validation_finished']}}
        raise AssertionError('Unexpected transport operation')

    def start(self, scheduler):
        scheduler.rediscover()
        lease = scheduler.pull('node-01')
        return scheduler.start('node-01', lease['task_id'], lease['token'])

    def test_archive_and_job_use_canonical_binding(self):
        self.assertEqual(self.adapter.validate_task(self.task)['job']['job_sha256'],
                         canonical_job_sha256(self.task.job))

    def test_new_registered_worker_arrives_while_queued(self):
        self.rows = []
        scheduler = self.scheduler()
        driver = Driver(scheduler, self.adapter)
        driver.discover()
        self.assertEqual(scheduler.snapshot()['workers'], {})
        self.rows.append(peer('node-02'))
        driver.discover()
        self.assertEqual(scheduler.pull('node-02')['task_id'], self.task.id)
        self.assertTrue(any(t.name == 'node-02' and p == adapter_module.STAGE for t, p, _, _ in self.calls))

    def test_initial_discovery_warms_fourteen_peers_concurrently_then_rotates_two(self):
        self.rows = [peer('node-%02d' % n) for n in range(1, 21)]
        scheduler = ElasticScheduler(self.root / 'warm.json', lambda: self.rows, self.adapter,
                                     Limits(14000, 14 * 256 * MB, max_parallel=14, max_workers=20),
                                     stop_on_uncertain=True)
        scheduler.submit([self.task])
        barrier, lock = threading.Barrier(14), threading.Lock()
        active, peak = 0, 0
        original = self.adapter.ssh
        def concurrent(target, program, *args, **kwargs):
            nonlocal active, peak
            if program != adapter_module.INSPECT:
                return original(target, program, *args, **kwargs)
            with lock:
                active += 1
                peak = max(peak, active)
            try:
                barrier.wait(timeout=3)
                return original(target, program, *args, **kwargs)
            finally:
                with lock:
                    active -= 1
        self.adapter.ssh = concurrent
        driver = Driver(scheduler, self.adapter)
        driver.discover()
        self.assertEqual(peak, 14)
        self.assertEqual(sum(bool(w['capacity']) for w in scheduler.snapshot()['workers'].values()), 14)
        self.assertEqual(len(self.adapter.observations()), 14)
        self.adapter.ssh = original
        driver.discover()
        inspected = [t.name for t, p, _, _ in self.calls if p == adapter_module.INSPECT]
        self.assertEqual(set(inspected[:14]), {'node-%02d' % n for n in range(1, 15)})
        self.assertEqual(set(inspected[14:]), {'node-15', 'node-16'})
        self.assertEqual(len(inspected), 16)
        self.assertEqual(sum(bool(w['capacity']) for w in scheduler.snapshot()['workers'].values()), 16)

    def test_discovery_width_never_exceeds_one_available_parallel_slot(self):
        self.rows = [peer('node-%02d' % n) for n in range(1, 4)]
        scheduler = ElasticScheduler(self.root / 'single.json', lambda: self.rows, self.adapter,
                                     Limits(1000, 256 * MB, max_parallel=1), stop_on_uncertain=True)
        driver = Driver(scheduler, self.adapter)
        driver.discover()
        self.assertEqual([t.name for t, p, _, _ in self.calls if p == adapter_module.INSPECT], ['node-01'])
        driver.discover()
        self.assertEqual([t.name for t, p, _, _ in self.calls if p == adapter_module.INSPECT], ['node-01', 'node-02'])

    def test_registry_is_rechecked_after_concurrent_warm_discovery(self):
        self.rows = [peer('node-01'), peer('node-02')]
        scheduler = self.scheduler()
        original = self.adapter.inspect
        barrier = threading.Barrier(2)
        def inspect(target):
            capacity = original(target)
            barrier.wait(timeout=3)
            self.rows = [peer('node-02')]
            return capacity
        self.adapter.inspect = inspect
        Driver(scheduler, self.adapter).discover()
        self.assertNotIn('node-01', scheduler.snapshot()['workers'])
        self.assertIsNotNone(scheduler.pull('node-02'))

    def test_new_worker_can_execute_while_original_worker_is_still_busy(self):
        scheduler = self.scheduler()
        second = self.make_task('pilot-02')
        scheduler.submit([second])
        second_started = threading.Event()
        first_finished = threading.Event()
        attempts = []
        def execute(target, lease):
            attempts.append((target.name, lease['task_id']))
            if lease['task_id'] == self.task.id:
                self.rows.append(peer('node-02'))
                if not second_started.wait(2):
                    raise TimeoutError('new peer was not dispatched alongside active worker')
                first_finished.set()
                return self.receipt(node=target.name)
            self.assertFalse(first_finished.is_set())
            second_started.set()
            return self.receipt(node=target.name, task=second)
        self.adapter.execute = execute
        snapshot = Driver(scheduler, self.adapter).run(4, poll_seconds=0.01)
        self.assertTrue(all(r['state'] == 'SUCCEEDED' for r in snapshot['tasks'].values()))
        self.assertEqual(sorted(attempts), [('node-01', self.task.id), ('node-02', second.id)])

    def test_slow_inspection_does_not_hold_scheduler_lock(self):
        scheduler = self.scheduler()
        entered, release, finished = threading.Event(), threading.Event(), threading.Event()
        original = self.adapter.inspect
        def inspect(target):
            entered.set()
            if not release.wait(2):
                raise TimeoutError('fixture inspection release missing')
            return original(target)
        self.adapter.inspect = inspect
        driver = Driver(scheduler, self.adapter)
        thread = threading.Thread(target=driver.discover)
        thread.start()
        self.assertTrue(entered.wait(1))
        reader = threading.Thread(target=lambda: (scheduler.snapshot(), finished.set()))
        reader.start()
        try:
            self.assertTrue(finished.wait(1), 'SSH discovery held the scheduler checkpoint lock')
        finally:
            release.set()
            thread.join(3)
            reader.join(3)
        self.assertFalse(thread.is_alive())
        self.assertFalse(reader.is_alive())

    def test_zero_cpu_never_stages_or_admits(self):
        self.cpu = 0
        scheduler = self.scheduler()
        scheduler.rediscover()
        self.assertFalse(scheduler.snapshot()['workers']['node-01']['capacity']['eligible'])
        self.assertFalse(any(p == adapter_module.STAGE for _, p, _, _ in self.calls))

    def test_unknown_cpu_fails_closed(self):
        self.cpu = None
        scheduler = self.scheduler()
        scheduler.rediscover()
        self.assertIsNone(scheduler.snapshot()['workers']['node-01']['capacity'])

    def test_zero_memory_never_admits(self):
        self.memory = 0
        scheduler = self.scheduler()
        scheduler.rediscover()
        self.assertFalse(scheduler.snapshot()['workers']['node-01']['capacity']['eligible'])

    def test_unknown_memory_fails_closed(self):
        self.memory = None
        scheduler = self.scheduler()
        scheduler.rediscover()
        self.assertIsNone(scheduler.snapshot()['workers']['node-01']['capacity'])

    def test_per_peer_cpu_and_single_slot_prevent_oversubscription(self):
        scheduler = self.scheduler()
        scheduler.submit([self.make_task('pilot-02')])
        scheduler.rediscover()
        first = scheduler.pull('node-01')
        self.assertIsNotNone(first)
        self.assertIsNone(scheduler.pull('node-01'))
        self.assertEqual(scheduler.snapshot()['reserved_slots'], 1)

    def test_memory_reservation_cannot_fit_smaller_peer(self):
        self.memory = 128 * MB
        scheduler = self.scheduler()
        scheduler.rediscover()
        self.assertIsNone(scheduler.pull('node-01'))

    def test_unregistered_target_is_never_connected(self):
        with self.assertRaises(ValueError):
            self.adapter.inspect(Target('other', 'other' + SUFFIX))
        self.assertEqual(self.calls, [])

    def test_authorization_revoked_between_inspection_and_stage(self):
        original = self.adapter.ssh
        def revoke(target, program, *args, **kwargs):
            result = original(target, program, *args, **kwargs)
            self.rows = []
            return result
        self.adapter.ssh = revoke
        with self.assertRaises(ValueError):
            self.adapter.inspect(Target(**peer('node-01')))
        self.assertEqual(len(self.calls), 1)

    def test_head_is_not_eligible_or_implicit_relay(self):
        self.inspection_overrides = {'on_head': True}
        with self.assertRaises(ValueError):
            self.adapter.inspect(Target(**peer('node-01')))
        self.assertFalse(any(p == adapter_module.STAGE for _, p, _, _ in self.calls))

    def test_repair_adapter_requires_fingerprint_and_binds_refresh_runtime(self):
        self.inspection_overrides = {'runtime_identity': None}
        with self.assertRaisesRegex(ValueError, 'runtime identity unknown'):
            self.adapter.inspect(Target(**self.rows[0]))
        self.assertEqual(len(self.calls), 1)
        self.inspection_overrides = {}
        self.adapter.inspect(Target(**self.rows[0]))
        self.inspection_overrides = {'runtime_identity': runtime_fixture('changed')}
        self.calls.clear()
        with self.assertRaisesRegex(ValueError, 'runtime identity changed'):
            self.adapter.inspect(Target(**self.rows[0]))
        self.assertEqual(len(self.calls), 1)

    def test_repair_controller_runtime_change_never_connects(self):
        with mock.patch.object(adapter_module, 'runtime_fingerprint', return_value=runtime_fixture('changed-controller')):
            with self.assertRaisesRegex(ValueError, 'controller runtime identity changed'):
                self.adapter.inspect(Target(**self.rows[0]))
        self.assertEqual(self.calls, [])

    def test_repair_discovery_retains_actual_python_stderr_instead_of_cache_valueerror(self):
        def failed(target, program, args=(), **kwargs):
            return adapter_module.bounded_process([sys.executable, '-c',
                "raise PermissionError(13, 'Permission denied', '/root/mscompute/gradio-terminal/studios.json')"], timeout=3)
        self.adapter.ssh = failed
        scheduler = self.scheduler()
        driver = Driver(scheduler, self.adapter)
        driver.discover()
        worker = scheduler.snapshot()['workers']['node-01']
        self.assertIsNone(worker['capacity'])
        self.assertIn('SSHOperationError', worker['blocked'])
        failure = driver.inspection_failures['node-01']
        self.assertEqual(failure['exception_type'], 'SSHOperationError')
        self.assertIn('PermissionError: [Errno 13]', failure['cause_chain'][0]['stderr'])
        self.assertNotIn('fresh quota/source discovery pending', failure['reason'])
        self.adapter.ssh = self.fake_ssh
        driver.discover()
        self.assertEqual(driver.inspection_failures, {})

    def test_positive_numbers_without_complete_visible_provenance_never_stage(self):
        for value in (None, {}, dict(provenance(), cpu={'mapping_status': 'unknown',
                                                       'visible_reads_complete': False})):
            with self.subTest(provenance=value):
                self.inspection_overrides = {'capacity_provenance': value}
                with self.assertRaisesRegex(ValueError, 'provenance'):
                    self.adapter.inspect(Target(**peer('node-01')))
        self.assertFalse(any(p == adapter_module.STAGE for _, p, _, _ in self.calls))

    def test_dynamic_duplicate_namespace_is_blocked(self):
        self.rows.append(peer('node-02'))
        self.inspection_overrides = {'node': 'same-namespace', 'source_ok': True}
        scheduler = self.scheduler()
        scheduler.rediscover()
        self.assertTrue(all(w['capacity'] is None for w in scheduler.snapshot()['workers'].values()))

    def test_durable_fixture_receipt_completes_and_is_retained(self):
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        receipt = self.adapter.execute(Target(**peer('node-01')), lease)
        self.assertTrue(scheduler.finish('node-01', lease['task_id'], lease['token'], receipt))
        self.assertEqual(scheduler.snapshot()['tasks'][self.task.id]['state'], 'SUCCEEDED')
        self.assertEqual(len(list((self.root / 'receipts').glob('*.json.z'))), 1)
        paths = list((self.root / 'receipts').glob('*.transport.json'))
        self.assertEqual(len(paths), 1)
        transport = json.loads(paths[0].read_text())
        self.assertEqual(transport['terminal']['event'], receipt['validation_finished'])
        self.assertEqual(transport['peer'], peer('node-01'))

    def test_stage_digest_mismatch_cannot_admit_worker(self):
        original = self.adapter.ssh
        def corrupt(target, program, *args, **kwargs):
            value = original(target, program, *args, **kwargs)
            if program == adapter_module.STAGE:
                value['archive_sha256'] = '0' * 64
            return value
        self.adapter.ssh = corrupt
        scheduler = self.scheduler()
        scheduler.rediscover()
        self.assertIsNone(scheduler.snapshot()['workers']['node-01']['capacity'])

    def test_staging_wrong_node_or_head_reply_never_admits(self):
        original = self.adapter.ssh
        for change in ({'node': 'different-runtime'}, {'on_head': True}):
            with self.subTest(change=change):
                def changed(target, program, *args, **kwargs):
                    value = original(target, program, *args, **kwargs)
                    if program == adapter_module.STAGE:
                        value.update(change)
                    return value
                self.adapter.ssh = changed
                with self.assertRaisesRegex(ValueError, 'staging identity'):
                    self.adapter.inspect(Target(**peer('node-01')))

    def test_missing_cleanup_confirmation_cannot_complete(self):
        original = self.adapter.ssh
        def uncertain(target, program, *args, **kwargs):
            value = original(target, program, *args, **kwargs)
            if program == adapter_module.COLLECT:
                value['terminal']['process_group_cleanup_confirmed'] = False
            return value
        self.adapter.ssh = uncertain
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        with self.assertRaises(ValueError):
            self.adapter.execute(Target(**peer('node-01')), lease)
        self.assertEqual(list((self.root / 'receipts').glob('*.json.z')), [])

    def test_cleanup_scope_cannot_be_omitted_or_upgraded_to_full_containment(self):
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        original = self.adapter.ssh
        for change in ({'cleanup_scope': None}, {'cleanup_scope': 'all_descendants'},
                       {'descendant_containment': 'VERIFIED'}):
            with self.subTest(change=change):
                def changed(target, program, *args, **kwargs):
                    value = original(target, program, *args, **kwargs)
                    if program == adapter_module.COLLECT:
                        value['terminal'].update(change)
                    return value
                self.adapter.ssh = changed
                with self.assertRaisesRegex(ValueError, 'scope'):
                    self.adapter.execute(Target(**peer('node-01')), lease)
        self.assertEqual(list((self.root / 'receipts').glob('*.json.z')), [])

    def test_wrong_node_receipt_is_rejected(self):
        def wrong(receipt):
            receipt['packet']['node'] = 'node-17'
            return receipt
        self.reply_transform = wrong
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        with self.assertRaises(ValueError):
            self.adapter.execute(Target(**peer('node-01')), lease)

    def test_implicit_relay_event_is_rejected_by_core(self):
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        receipt = self.receipt()
        receipt['validation_finished']['event'] = 'head_job_relay'
        with self.assertRaises(ValueError):
            scheduler.finish('node-01', self.task.id, lease['token'], receipt)

    def test_wrong_cohort_attempt_and_job_digest_each_rejected(self):
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        for field in ('cohort_id', 'attempt_id', 'job_sha256'):
            with self.subTest(field=field):
                receipt = self.receipt()
                receipt['packet'][field] = 'different'
                with self.assertRaises(ValueError):
                    scheduler.finish('node-01', self.task.id, lease['token'], receipt)

    def test_changed_command_contract_rejects_old_job_digest(self):
        job = copy.deepcopy(self.task.job)
        job['commands'][0]['min_tests'] = 2
        with self.assertRaises(ValueError):
            self.make_task(job=job).normalized()

    def test_min_tests_zero_or_missing_blocks_adapter(self):
        for value in (0, None):
            with self.subTest(value=value):
                job = copy.deepcopy(self.task.job)
                if value is None:
                    del job['commands'][0]['min_tests']
                else:
                    job['commands'][0]['min_tests'] = value
                job['job_sha256'] = canonical_job_sha256(job)
                with self.assertRaises(ValueError):
                    self.adapter.validate_task(self.make_task(job=job))

    def test_task_deadline_reserves_remote_runner_and_collection_headroom(self):
        job = copy.deepcopy(self.task.job)
        job['commands'][0]['timeout_seconds'] = 60
        job['job_sha256'] = canonical_job_sha256(job)
        with self.assertRaisesRegex(ValueError, 'deadline lacks'):
            self.adapter.validate_task(self.make_task(job=job, timeout_seconds=90))
        self.assertTrue(self.adapter.validate_task(self.make_task(job=job, timeout_seconds=91)))

    def test_empty_suite_cannot_be_reported_as_success(self):
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        receipt = self.receipt(tests=0)
        receipt['packet']['commands'][0]['matches_expectation'] = True
        receipt['packet']['all_expected'] = receipt['validation_finished']['all_expected'] = True
        with self.assertRaises(ValueError):
            scheduler.finish('node-01', self.task.id, lease['token'], receipt)

    def test_all_skipped_tests_are_known_failure_never_pass(self):
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        self.assertTrue(scheduler.finish('node-01', self.task.id, lease['token'],
                                         self.receipt(tests=1, skipped=1)))
        self.assertEqual(scheduler.snapshot()['tasks'][self.task.id]['state'], 'FAILED')

    def test_reported_ok_below_minimum_is_rejected(self):
        job = copy.deepcopy(self.task.job)
        job['commands'][0]['min_tests'] = 2
        job['job_sha256'] = canonical_job_sha256(job)
        self.task = self.make_task(job=job)
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        with self.assertRaises(ValueError):
            scheduler.finish('node-01', self.task.id, lease['token'], self.receipt())

    def test_known_test_failure_is_terminal_without_retry(self):
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        self.assertTrue(scheduler.finish('node-01', self.task.id, lease['token'], self.receipt(failed=True)))
        self.assertEqual(scheduler.snapshot()['tasks'][self.task.id]['state'], 'FAILED')
        self.assertIsNone(scheduler.pull('node-01'))

    def test_forged_test_count_is_recomputed(self):
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        receipt = self.receipt()
        receipt['packet']['commands'][0]['test_counts']['tests_executed'] = 100
        with self.assertRaises(ValueError):
            scheduler.finish('node-01', self.task.id, lease['token'], receipt)

    def test_format_difference_requires_unchanged_source(self):
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        receipt = self.receipt()
        receipt['packet']['final_source'][0]['sha256'] = '0' * 64
        with self.assertRaises(ValueError):
            scheduler.finish('node-01', self.task.id, lease['token'], receipt)

    def test_timeout_remains_uncertain_and_never_starts_duplicate(self):
        scheduler = self.scheduler()
        def timeout(target, lease):
            raise subprocess.TimeoutExpired('ssh', 1)
        self.adapter.execute = timeout
        snapshot = Driver(scheduler, self.adapter).run(1, poll_seconds=0.01)
        record = snapshot['tasks'][self.task.id]
        self.assertEqual(record['state'], 'UNCERTAIN')
        self.assertEqual(record['attempts'], 1)
        recovered = ElasticScheduler.recover(self.root / 'checkpoint.json', lambda: self.rows, self.adapter)
        recovered.rediscover()
        self.assertIsNone(recovered.pull('node-01'))

    def test_started_recovery_never_reexecutes_mutational_task(self):
        scheduler = self.scheduler()
        self.start(scheduler)
        recovered = ElasticScheduler.recover(self.root / 'checkpoint.json', lambda: self.rows, self.adapter)
        self.assertEqual(recovered.snapshot()['tasks'][self.task.id]['state'], 'UNCERTAIN')
        recovered.rediscover()
        self.assertIsNone(recovered.pull('node-01'))

    def test_retry_safe_or_multiple_attempts_rejected(self):
        for changes in ({'retry_safe': True}, {'max_attempts': 2}):
            with self.assertRaises(ValueError):
                self.adapter.validate_task(self.make_task(**changes))

    def test_larger_than_two_cpu_worker_task_rejected(self):
        with self.assertRaises(ValueError):
            self.adapter.validate_task(self.make_task(cpu_millis=3000))

    def test_second_head_cannot_own_same_checkpoint(self):
        if os.name != 'posix':
            self.skipTest('head fence requires the authorized Linux offload runtime')
        checkpoint = self.root / 'fenced.json'
        with HeadFence(checkpoint):
            with self.assertRaises(RuntimeError):
                with HeadFence(checkpoint):
                    self.fail('second head acquired live fence')
        with HeadFence(checkpoint):
            self.assertTrue(Path(str(checkpoint) + '.lock').exists())

    def cli(self, output_name):
        tasks = self.root / 'tasks.json'
        tasks.write_text(json.dumps([asdict(self.task)]))
        output = self.root / output_name
        argv = ['--archive', str(self.root / 'source.json.z'), '--tasks', str(tasks),
                '--checkpoint', str(self.root / 'checkpoint.json'),
                '--receipts', str(self.root / 'receipts'), '--output', str(output),
                '--cpu-millis', '4000', '--memory-bytes', str(1024 * MB),
                '--worker-memory-bytes', str(512 * MB), '--parallel', '2', '--deadline', '30']
        # Exercise the actual parser/fence/archive/core constructors. Only the
        # network-running loop is replaced, leaving tasks truthfully PENDING.
        with mock.patch.object(adapter_module, 'SSHAdapter', return_value=self.adapter), \
             mock.patch.object(adapter_module.Driver, 'run', autospec=True,
                               side_effect=lambda driver, seconds: driver.scheduler.snapshot()) as run:
            code = adapter_module.main(argv)
        self.assertEqual(run.call_args.args[1], 30)
        return code, json.loads(output.read_text())

    def test_actual_cli_constructs_checkpoint_with_core_uncertainty_policy(self):
        code, summary = self.cli('fresh-result.json')
        checkpoint = json.loads((self.root / 'checkpoint.json').read_text())['data']
        self.assertTrue(checkpoint['stop_on_uncertain'])
        self.assertEqual(code, 2)
        self.assertFalse(summary['all_succeeded'])
        self.assertEqual(summary['tasks'][self.task.id]['state'], 'PENDING')

    def test_actual_cli_recovers_same_bound_policy_and_preserves_one_task(self):
        self.cli('first-result.json')
        code, summary = self.cli('recovered-result.json')
        checkpoint = json.loads((self.root / 'checkpoint.json').read_text())['data']
        self.assertTrue(checkpoint['stop_on_uncertain'])
        self.assertEqual(len(checkpoint['tasks']), 1)
        self.assertEqual(checkpoint['tasks'][self.task.id]['attempts'], 0)
        self.assertEqual(code, 2)
        self.assertFalse(summary['all_succeeded'])

    def test_actual_cli_rejects_permissive_checkpoint_before_recovery_write(self):
        scheduler = ElasticScheduler(self.root / 'checkpoint.json', lambda: self.rows, self.adapter,
                                     Limits(4000, 1024 * MB, max_parallel=2, max_workers=20),
                                     stop_on_uncertain=False)
        scheduler.submit([self.task])
        checkpoint = (self.root / 'checkpoint.json').read_bytes()
        with self.assertRaisesRegex(ValueError, 'checkpoint admission policy mismatch'):
            self.cli('incompatible-result.json')
        self.assertEqual((self.root / 'checkpoint.json').read_bytes(), checkpoint)
        self.assertFalse((self.root / 'incompatible-result.json').exists())

    def test_same_completion_is_idempotent_conflicting_duplicate_rejected(self):
        scheduler = self.scheduler()
        lease = self.start(scheduler)
        receipt = self.receipt()
        self.assertTrue(scheduler.finish('node-01', self.task.id, lease['token'], receipt))
        self.assertTrue(scheduler.finish('node-01', self.task.id, lease['token'], receipt))
        changed = copy.deepcopy(receipt)
        changed['packet']['unexpected'] = True
        with self.assertRaises(ValueError):
            scheduler.finish('node-01', self.task.id, lease['token'], changed)

    def test_remote_programs_are_python_syntax_valid(self):
        for name in ('INSPECT', 'STAGE', 'EXECUTE', 'COLLECT'):
            with self.subTest(program=name):
                compile(getattr(adapter_module, name), '<remote-' + name + '>', 'exec')


class EmbeddedPrograms(unittest.TestCase):
    """Execute the real INSPECT/STAGE strings against a temporary virtual root."""
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.concrete_path = type(self.root)
        self.blocked = set()
        self.affinity = set(range(8))
        self.write('/proc/meminfo', 'MemAvailable: 8388608 kB\n')
        self.write('/proc/self/cgroup', '')
        self.write('/proc/self/mountinfo', '')
        self.runtime = runtime_fixture()
        self.write('/proc/sys/kernel/random/boot_id', self.runtime['boot_id'] + '\n')
        namespace_dir = self.root / 'proc/self/ns'
        namespace_dir.mkdir(parents=True)
        for name, inode in self.runtime['namespaces'].items():
            (namespace_dir / name).symlink_to('%s:[%d]' % (name, inode))

    def write(self, path, value):
        filename = self.root / path.lstrip('/')
        filename.parent.mkdir(parents=True, exist_ok=True)
        filename.write_text(str(value))

    def mount(self, root, point, version, controllers=''):
        def escaped(value):
            return value.replace('\\', '\\134').replace(' ', '\\040').replace('\t', '\\011').replace('\n', '\\012')
        return ('31 20 0:26 %s %s rw,nosuid - %s cgroup rw%s\n' % (
            escaped(root), escaped(point), 'cgroup2' if version == 2 else 'cgroup',
            ',' + controllers if controllers else ''))

    def ancestors(self, leaf, stop):
        while True:
            yield leaf
            if leaf == stop:
                break
            leaf = posixpath.dirname(leaf)

    def v1(self, membership='/kubepods/burstable/pod-A/container-A', root=None,
           cpu_point='/sys/fs/cgroup/cpu,cpuacct', memory_point='/sys/fs/cgroup/memory'):
        root = root or membership
        self.write('/proc/self/cgroup', '2:cpu,cpuacct:%s\n3:memory:%s\n' % (membership, membership))
        self.write('/proc/self/mountinfo', self.mount(root, cpu_point, 1, 'cpu,cpuacct') +
                   self.mount(root, memory_point, 1, 'memory'))
        suffix = membership[len(root):].lstrip('/') if root != '/' and membership.startswith(root) else membership.lstrip('/') if root == '/' else ''
        cpu_leaf = posixpath.join(cpu_point, suffix) if suffix else cpu_point
        memory_leaf = posixpath.join(memory_point, suffix) if suffix else memory_point
        for directory in self.ancestors(cpu_leaf, cpu_point):
            self.write(directory + '/cpu.cfs_quota_us', '200000')
            self.write(directory + '/cpu.cfs_period_us', '100000')
        for directory in self.ancestors(memory_leaf, memory_point):
            self.write(directory + '/memory.limit_in_bytes', 2 * 1024**3)
            self.write(directory + '/memory.usage_in_bytes', 0)
        return cpu_leaf, memory_leaf, cpu_point, memory_point

    def v2(self, membership='/pod/leaf', root='/', point='/sys/fs/cgroup'):
        self.write('/proc/self/cgroup', '0::' + membership + '\n')
        self.write('/proc/self/mountinfo', self.mount(root, point, 2))
        suffix = membership[len(root):].lstrip('/') if root != '/' and membership.startswith(root) else membership.lstrip('/') if root == '/' else ''
        leaf = posixpath.join(point, suffix) if suffix else point
        for directory in self.ancestors(leaf, point):
            self.write(directory + '/cpu.max', '200000 100000')
            self.write(directory + '/memory.max', 2 * 1024**3)
            self.write(directory + '/memory.current', 0)
        return leaf, point

    def program(self, source, args, data=b'', node='node-A'):
        concrete, root, blocked = self.concrete_path, self.root, self.blocked
        def virtual_path(value='.'):
            path = concrete(value)
            if str(path) in blocked:
                raise PermissionError('fixture unreadable ' + str(path))
            if path == root or root in path.parents:
                return path
            return root / str(path).lstrip('/')
        virtual_path.home = lambda: root / 'home'
        output = io.StringIO()
        with io.TextIOWrapper(io.BytesIO(data)) as input_stream:
            with mock.patch.object(pathlib, 'Path', virtual_path), \
                 mock.patch.object(platform, 'node', return_value=node), \
                 mock.patch.object(os, 'sched_getaffinity', return_value=self.affinity, create=True), \
                 mock.patch.object(shutil, 'which', return_value=None), \
                 mock.patch.object(sys, 'argv', ['-c', *map(str, args)]), \
                 mock.patch.object(sys, 'stdin', input_stream), redirect_stdout(output):
                exec(compile(source, '<actual-embedded-program>', 'exec'), {'__name__': '__fixture__'})
        return json.loads(output.getvalue().splitlines()[-1])

    def inspect(self):
        return self.program(adapter_module.INSPECT, ['/snapshot', base64.b64encode(b'{}').decode(),
                            512 * MB, guard_fixture()])

    def test_actual_inspect_v1_kubernetes_exact_mount_root(self):
        self.v1()
        row = self.inspect()
        self.assertEqual((row['cpu_millis'], row['memory_bytes'], row['cpu_ids']), (2000, 512 * MB, [0, 1]))
        p = row['capacity_provenance']
        self.assertEqual(p['cpu']['mapping_status'], 'resolved')
        self.assertEqual(p['cpu']['mountpoint'], '/sys/fs/cgroup/cpu,cpuacct')
        self.assertEqual(p['ancestor_coverage'], 'UNKNOWN')
        self.assertEqual(p['dedicated_capacity'], 'NOT_ESTABLISHED')

    def test_actual_inspect_v1_uses_lower_visible_ancestor_bounds(self):
        cpu, memory, _, _ = self.v1(root='/kubepods')
        self.write(posixpath.dirname(cpu) + '/cpu.cfs_quota_us', 150000)
        self.write(posixpath.dirname(memory) + '/memory.limit_in_bytes', 128 * MB)
        self.write(posixpath.dirname(memory) + '/memory.usage_in_bytes', 64 * MB)
        row = self.inspect()
        self.assertEqual((row['cpu_millis'], row['memory_bytes']), (1500, 64 * MB))
        self.assertEqual(len(row['capacity_provenance']['cpu']['observations']), 4)

    def test_actual_inspect_v2_uses_lower_visible_ancestor_bounds(self):
        leaf, _ = self.v2()
        self.write(posixpath.dirname(leaf) + '/cpu.max', '50000 100000')
        self.write(posixpath.dirname(leaf) + '/memory.max', 128 * MB)
        self.write(posixpath.dirname(leaf) + '/memory.current', 32 * MB)
        row = self.inspect()
        self.assertEqual((row['cpu_millis'], row['memory_bytes']), (500, 96 * MB))

    def test_actual_inspect_slash_mapping_requires_membership_witness(self):
        _, point = self.v2(membership='/', root='/kubepods/pod-A/container-A')
        self.write(point + '/cgroup.procs', str(os.getpid()) + '\n')
        row = self.inspect()
        self.assertEqual(row['cpu_millis'], 2000)
        self.assertEqual(row['memory_bytes'], 512 * MB)
        p = row['capacity_provenance']
        self.assertEqual(p['cpu']['mapping_status'], 'namespace_relative_established')
        self.assertEqual(p['cpu']['hidden_ancestors'], 'UNKNOWN')
        self.assertEqual(p['effective_capacity'], 'UNKNOWN')
        self.assertIn('UNKNOWN', row['reason'])

    def test_actual_inspect_slash_without_membership_witness_is_unknown(self):
        self.v2(membership='/', root='/kubepods/pod-A/container-A')
        row = self.inspect()
        self.assertIsNone(row['cpu_millis'])
        self.assertIsNone(row['memory_bytes'])
        self.assertEqual(row['capacity_provenance']['cpu']['mapping_status'], 'unknown')

    def test_actual_inspect_unrelated_mount_does_not_fall_back_to_root(self):
        self.v1(membership='/kubepods/pod-A/container-A', root='/kubepods/pod-B/container-B')
        row = self.inspect()
        self.assertIsNone(row['cpu_millis'])
        self.assertIsNone(row['memory_bytes'])
        self.assertEqual(row['capacity_provenance']['cpu']['observations'], [])
        self.assertIn('unresolved', row['reason'])

    def test_actual_inspect_decodes_mountinfo_spaces_and_backslashes(self):
        self.v1(cpu_point='/sys/fs/cgroup/cpu space', memory_point='/sys/fs/cgroup/memory\\name')
        row = self.inspect()
        self.assertEqual(row['cpu_millis'], 2000)
        self.assertEqual(row['memory_bytes'], 512 * MB)
        self.assertEqual(row['capacity_provenance']['memory']['mountpoint'], '/sys/fs/cgroup/memory\\name')

    def test_actual_inspect_missing_quota_or_period_is_unknown_not_zero(self):
        cpu, _, _, _ = self.v1()
        for filename in ('cpu.cfs_quota_us', 'cpu.cfs_period_us'):
            with self.subTest(filename=filename):
                self.blocked = {cpu + '/' + filename}
                row = self.inspect()
                self.assertIsNone(row['cpu_millis'])
                self.assertFalse(row['capacity_provenance']['cpu']['visible_reads_complete'])
                self.assertIn('unreadable', row['reason'])

    def test_actual_inspect_unreadable_memory_usage_is_unknown(self):
        _, memory, _, _ = self.v1()
        self.blocked.add(memory + '/memory.usage_in_bytes')
        row = self.inspect()
        self.assertIsNone(row['memory_bytes'])
        self.assertFalse(row['capacity_provenance']['memory']['visible_reads_complete'])
        self.assertEqual(row['cpu_millis'], 2000)

    def test_actual_inspect_unreadable_visible_ancestor_retains_incomplete_provenance(self):
        cpu, _, point, _ = self.v1(root='/kubepods')
        self.blocked.add(point + '/cpu.cfs_period_us')
        row = self.inspect()
        p = row['capacity_provenance']['cpu']
        self.assertIsNone(row['cpu_millis'])
        self.assertFalse(p['visible_reads_complete'])
        self.assertTrue(any(r['path'] == cpu and r['status'] == 'finite' for r in p['observations']))
        self.assertTrue(any(r['path'] == point and r['status'] == 'unknown' for r in p['observations']))

    def test_actual_inspect_zero_remaining_and_zero_quota_are_measured_zero(self):
        cpu, memory, _, _ = self.v1()
        self.write(cpu + '/cpu.cfs_quota_us', 0)
        self.write(memory + '/memory.limit_in_bytes', 32 * MB)
        self.write(memory + '/memory.usage_in_bytes', 64 * MB)
        row = self.inspect()
        self.assertEqual((row['cpu_millis'], row['memory_bytes']), (0, 0))
        self.assertTrue(row['capacity_provenance']['cpu']['visible_reads_complete'])

    def test_actual_inspect_unlimited_memory_does_not_manufacture_entitlement(self):
        for version in (1, 2):
            with self.subTest(version=version):
                if version == 1:
                    cpu, memory, _, _ = self.v1()
                    self.write(cpu + '/cpu.cfs_quota_us', -1)
                    self.write(memory + '/memory.limit_in_bytes', 1 << 62)
                else:
                    leaf, _ = self.v2(membership='/', root='/')
                    self.write(leaf + '/cpu.max', 'max 100000')
                    self.write(leaf + '/memory.max', 'max')
                row = self.inspect()
                self.assertEqual(row['cpu_millis'], 2000)
                self.assertIsNone(row['memory_bytes'])
                self.assertEqual(row['capacity_provenance']['cpu_bound_kind'], 'affinity_policy_only')
                self.assertIn('entitlement unknown', row['reason'])

    def test_actual_inspect_unlimited_leaf_keeps_finite_parent_limit(self):
        leaf, _ = self.v2()
        self.write(leaf + '/cpu.max', 'max 100000')
        self.write(leaf + '/memory.max', 'max')
        self.write(posixpath.dirname(leaf) + '/cpu.max', '75000 100000')
        self.write(posixpath.dirname(leaf) + '/memory.max', 96 * MB)
        row = self.inspect()
        self.assertEqual((row['cpu_millis'], row['memory_bytes']), (750, 96 * MB))

    def test_actual_inspect_memavailable_and_affinity_reduce_policy_caps(self):
        self.v1()
        self.affinity = {7}
        self.write('/proc/meminfo', 'MemAvailable: 65536 kB\n')
        row = self.inspect()
        self.assertEqual((row['cpu_millis'], row['memory_bytes'], row['cpu_ids']), (1000, 64 * MB, [7]))

    def test_actual_inspect_broadest_mount_exposes_parent_limits(self):
        _, _, point, _ = self.v1(root='/kubepods')
        self.write(point + '/cpu.cfs_quota_us', 125000)
        filename = self.root / 'proc/self/mountinfo'
        filename.write_text(filename.read_text() + self.mount('/kubepods/burstable/pod-A/container-A', '/a/leaf', 1, 'cpu,cpuacct'))
        self.write('/a/leaf/cpu.cfs_quota_us', 200000)
        self.write('/a/leaf/cpu.cfs_period_us', 100000)
        row = self.inspect()
        self.assertEqual(row['cpu_millis'], 1250)
        self.assertEqual(row['capacity_provenance']['cpu']['mount_root'], '/kubepods')

    def test_actual_inspect_invalid_period_or_empty_affinity_cannot_admit(self):
        cpu, _, _, _ = self.v1()
        self.write(cpu + '/cpu.cfs_period_us', 0)
        self.assertIsNone(self.inspect()['cpu_millis'])
        self.affinity = set()
        row = self.inspect()
        self.assertIsNone(row['cpu_millis'])
        self.assertEqual(row['cpu_ids'], [])

    def stage_inputs(self):
        data = b'fixture source\n'
        packet = {'files': {'unit.txt': base64.b64encode(data).decode()}, 'sha256': {'unit.txt': digest(data)}}
        blob = zlib.compress(canonical(packet))
        archive_hash = digest(blob)
        remote = '/tmp/omegavps-reality-' + archive_hash[:20]
        manifest = {'archive_sha256': archive_hash, 'files': packet['sha256']}
        installer = ("import pathlib\npathlib.Path('/installer-called').write_text('called')\n"
                     "r=pathlib.Path(%r)\nr.mkdir(parents=True)\n(r/'unit.txt').write_bytes(%r)\n"
                     "(r/'snapshot-manifest.json').write_text(%r)\n" % (remote, data, json.dumps(manifest)))
        return blob, [archive_hash, base64.b64encode(installer.encode()).decode(), 'node-A',
                      guard_fixture(self.runtime, 'node-A')], remote

    def marker_denied(self):
        original = self.concrete_path.stat
        marker = self.root / 'root/mscompute/gradio-terminal/studios.json'
        def stat(path, *args, **kwargs):
            if path == marker:
                raise PermissionError(13, 'Permission denied', str(path))
            return original(path, *args, **kwargs)
        return mock.patch.object(self.concrete_path, 'stat', stat)

    def execute_inputs(self, remote='/snapshot'):
        return [remote, base64.b64encode(b'{}').decode(), 'node-A', 256 * MB, 10,
                '[0]', 1, base64.b64encode(b'{}').decode(), base64.b64encode(b'null').decode(),
                guard_fixture(self.runtime, 'node-A')]

    def test_repair_permission_denied_inspect_retains_indeterminate_and_measures(self):
        self.v1()
        with self.marker_denied():
            row = self.inspect()
        self.assertIsNone(row['on_head'])
        self.assertEqual(row['head_marker']['status'], 'indeterminate')
        self.assertEqual(row['head_marker']['error']['type'], 'PermissionError')
        self.assertEqual(row['head_marker']['error']['errno'], 13)
        self.assertEqual(row['runtime_identity'], self.runtime)
        self.assertEqual(row['head_identity']['decision'], 'peer')
        self.assertEqual((row['cpu_millis'], row['memory_bytes']), (2000, 512 * MB))
        self.assertEqual(row['capacity_provenance']['effective_capacity'], 'UNKNOWN')

    def test_repair_permission_denied_stage_installs_with_indeterminate_marker(self):
        blob, args, remote = self.stage_inputs()
        with self.marker_denied():
            row = self.program(adapter_module.STAGE, args, blob)
        self.assertIsNone(row['on_head'])
        self.assertEqual(row['head_marker']['status'], 'indeterminate')
        self.assertEqual(row['runtime_identity'], self.runtime)
        self.assertEqual((self.root / remote.lstrip('/') / 'unit.txt').read_bytes(), b'fixture source\n')

    def test_repair_permission_denied_execute_passes_identity_before_first_write(self):
        blob, args, remote = self.stage_inputs()
        self.program(adapter_module.STAGE, args, blob)
        execute = self.execute_inputs(remote)
        execute[7] = base64.b64encode((self.root / remote.lstrip('/') / 'snapshot-manifest.json').read_bytes()).decode()
        before = self.files()
        with self.marker_denied(), mock.patch.object(os, 'open', side_effect=RuntimeError('fixture first-write barrier')) as opened:
            with self.assertRaisesRegex(RuntimeError, 'fixture first-write barrier'):
                self.program(adapter_module.EXECUTE, execute)
        opened.assert_called_once()
        self.assertEqual(self.files(), before)

    def test_repair_same_head_unknown_and_changed_runtime_reject_before_writes(self):
        # All three actual embedded programs must refuse before even inspecting
        # source or invoking an installer/slot. Hostnames alone are insufficient.
        blob, stage_args, _ = self.stage_inputs()
        inspect_args = ['/snapshot', base64.b64encode(b'{}').decode(), 512 * MB, guard_fixture()]
        for name, original, data in (('INSPECT', inspect_args, b''), ('STAGE', stage_args, blob),
                                     ('EXECUTE', self.execute_inputs(), b'')):
            for condition in ('same-head', 'same-boot-other-namespace', 'unknown', 'changed-boot', 'changed-namespace'):
                with self.subTest(program=name, condition=condition):
                    args = list(original)
                    contract = {'controller': runtime_fixture('controller', 200),
                                'peer': self.runtime, 'node': 'node-A'}
                    if condition == 'same-head':
                        contract['controller'] = self.runtime
                    elif condition == 'same-boot-other-namespace':
                        contract['controller'] = runtime_fixture('peer', 900)
                    elif condition == 'unknown':
                        contract['controller'] = None
                    elif condition == 'changed-boot':
                        contract['peer'] = runtime_fixture('changed', 100)
                    else:
                        contract['peer'] = runtime_fixture('peer', 900)
                    args[-1] = base64.b64encode(canonical(contract)).decode()
                    before = self.files()
                    with self.marker_denied(), mock.patch.object(os, 'open') as opened:
                        with self.assertRaisesRegex(ValueError, 'runtime|head'):
                            self.program(getattr(adapter_module, name), args, data)
                    opened.assert_not_called()
                    self.assertEqual(self.files(), before)

    def test_repair_unknown_peer_procfs_rejects_before_stage_or_execute_write(self):
        blob, args, _ = self.stage_inputs()
        for missing in ('proc/sys/kernel/random/boot_id', 'proc/self/ns/pid'):
            path = self.root / missing
            saved = path.read_bytes() if path.is_file() else os.readlink(path)
            is_link = path.is_symlink()
            path.unlink()
            try:
                for name, values in (('INSPECT', ['/snapshot', base64.b64encode(b'{}').decode(), 512 * MB, guard_fixture()]),
                                     ('STAGE', args), ('EXECUTE', self.execute_inputs())):
                    with self.subTest(program=name, missing=missing), self.marker_denied():
                        before = self.files()
                        with self.assertRaisesRegex(ValueError, 'runtime.*unknown'):
                            self.program(getattr(adapter_module, name), values, blob if name == 'STAGE' else b'')
                        self.assertEqual(self.files(), before)
            finally:
                if is_link:
                    path.symlink_to(saved)
                else:
                    path.write_bytes(saved)

    def test_repair_present_marker_rejects_all_programs_even_with_distinct_boot(self):
        blob, args, _ = self.stage_inputs()
        self.write('/root/mscompute/gradio-terminal/studios.json', '{}')
        for name, values in (('INSPECT', ['/snapshot', base64.b64encode(b'{}').decode(), 512 * MB, guard_fixture()]),
                             ('STAGE', args), ('EXECUTE', self.execute_inputs())):
            with self.subTest(program=name), mock.patch.object(os, 'open') as opened:
                before = self.files()
                with self.assertRaisesRegex(ValueError, 'head .* forbidden before write'):
                    self.program(getattr(adapter_module, name), values, blob if name == 'STAGE' else b'')
                opened.assert_not_called()
                self.assertEqual(self.files(), before)

    def files(self):
        return {str(p.relative_to(self.root)): p.read_bytes() for p in self.root.rglob('*') if p.is_file()}

    def test_actual_stage_changed_identity_rejects_before_read_or_installer(self):
        blob, args, _ = self.stage_inputs()
        before = self.files()
        with self.assertRaisesRegex(ValueError, 'identity changed before write'):
            self.program(adapter_module.STAGE, args, b'not even a valid archive', node='node-B')
        self.assertEqual(self.files(), before)

    def test_actual_stage_head_marker_rejects_before_installer(self):
        blob, args, _ = self.stage_inputs()
        self.write('/root/mscompute/gradio-terminal/studios.json', '{}')
        before = self.files()
        with self.assertRaisesRegex(ValueError, 'head staging forbidden before write'):
            self.program(adapter_module.STAGE, args, blob)
        self.assertEqual(self.files(), before)

    def test_actual_stage_legitimate_node_invokes_installer_and_verifies_source(self):
        blob, args, remote = self.stage_inputs()
        row = self.program(adapter_module.STAGE, args, blob)
        self.assertEqual(row['node'], 'node-A')
        self.assertIs(row['on_head'], False)
        self.assertEqual(row['runtime_identity'], self.runtime)
        self.assertEqual(row['archive_sha256'], args[0])
        self.assertTrue(row['source_ok'])
        self.assertEqual((self.root / 'installer-called').read_text(), 'called')
        self.assertEqual((self.root / remote.lstrip('/') / 'unit.txt').read_bytes(), b'fixture source\n')

    def test_actual_stage_bad_digest_never_invokes_installer(self):
        blob, args, _ = self.stage_inputs()
        before = self.files()
        args[0] = '0' * 64
        with self.assertRaisesRegex(ValueError, 'archive mismatch'):
            self.program(adapter_module.STAGE, args, blob)
        self.assertEqual(self.files(), before)


class KernelPermissionPrograms(unittest.TestCase):
    """Real Linux EACCES and embedded programs, with only fixture writes."""
    def test_repair_actual_kernel_eacces_inspect_stage_and_execute(self):
        self.assertEqual(os.name, 'posix')
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            root.chmod(0o777)  # Disposable child can drop root before stat.
            private = root / 'private'
            private.mkdir()
            marker = private / 'studios.json'
            marker.write_text('{}')
            private.chmod(0)
            data = b'permission fixture\n'
            packet = {'files': {'unit.txt': base64.b64encode(data).decode()},
                      'sha256': {'unit.txt': digest(data)}}
            blob = zlib.compress(canonical(packet))
            archive_hash = digest(blob)
            remote = '/tmp/omegavps-reality-' + archive_hash[:20]
            manifest = {'archive_sha256': archive_hash, 'files': packet['sha256']}
            installer = ("import pathlib\nr=pathlib.Path(%r)\nr.mkdir()\n"
                         "(r/'unit.txt').write_bytes(%r)\n"
                         "(r/'snapshot-manifest.json').write_text(%r)\n" % (remote, data, json.dumps(manifest)))
            runtime = adapter_module.runtime_fingerprint()
            contract = guard_fixture(runtime, platform.node())
            programs = [
                ('INSPECT', ['/nonexistent-fixture-snapshot', base64.b64encode(b'{}').decode(), 512 * MB, contract], b''),
                ('STAGE', [archive_hash, base64.b64encode(installer.encode()).decode(), platform.node(), contract], blob),
                ('EXECUTE', [remote, base64.b64encode(b'{}').decode(), platform.node(), 256 * MB, 10,
                             json.dumps([min(os.sched_getaffinity(0))]), 1,
                             base64.b64encode(canonical(manifest)).decode(), base64.b64encode(b'null').decode(), contract], b''),
            ]
            try:
                for name, args, stdin in programs:
                    with self.subTest(program=name):
                        harness = r'''
import base64,json,os,pathlib
concrete=type(pathlib.Path('.')); actual_open=os.open
marker=concrete(%r); remote=%r; root=concrete(%r)
def path(value='.'):
 if str(value)=='/root/mscompute/gradio-terminal/studios.json':return marker
 if str(value)==remote:return root/'snapshot'
 return concrete(value)
path.home=lambda:root/'home'
def opened(value,*args,**kwargs):
 if str(value).startswith('/tmp/omegavps-elastic-slot-'):raise RuntimeError('FIXTURE_FIRST_WRITE')
 return actual_open(value,*args,**kwargs)
pathlib.Path=path; os.open=opened
if os.geteuid()==0:
 os.setgroups([]); os.setgid(65534); os.setuid(65534)
try:marker.stat()
except PermissionError as error:denial={'type':type(error).__name__,'errno':error.errno}
else:raise AssertionError('kernel PermissionError was not reproduced')
try:exec(compile(base64.b64decode(%r),'<actual-permission-program>','exec'),{'__name__':'__fixture__'})
except RuntimeError as error:
 if str(error)!='FIXTURE_FIRST_WRITE':raise
 print(json.dumps({'first_write_reached':True}))
print(json.dumps({'kernel_denial':denial,'effective_uid':os.geteuid()}))
''' % (str(marker), remote, str(root), base64.b64encode(getattr(adapter_module, name).encode()).decode())
                        result = subprocess.run([sys.executable, '-B', '-c', harness, *map(str, args)],
                                                input=stdin, capture_output=True, timeout=8, cwd=root)
                        self.assertEqual(result.returncode, 0, result.stderr.decode(errors='replace'))
                        lines = [json.loads(line) for line in result.stdout.splitlines()]
                        self.assertEqual(lines[-1]['kernel_denial'], {'type': 'PermissionError', 'errno': 13})
                        self.assertNotEqual(lines[-1]['effective_uid'], 0)
                        if name == 'EXECUTE':
                            self.assertTrue(lines[0]['first_write_reached'])
                            self.assertFalse((root / 'snapshot/verification-results').exists())
                        else:
                            self.assertIsNone(lines[0]['on_head'])
                            self.assertEqual(lines[0]['head_marker']['status'], 'indeterminate')
                            self.assertEqual(lines[0]['runtime_identity'], runtime)
            finally:
                private.chmod(0o700)


class BoundedPipePrograms(unittest.TestCase):
    """Real disposable local subprocesses; no SSH connections or shell."""
    def capture(self, source, **kwargs):
        spawn = subprocess.Popen
        self.processes = []
        def owned(*args, **options):
            process = spawn(*args, **options)
            self.processes.append(process)
            return process
        with mock.patch.object(adapter_module.subprocess, 'Popen', side_effect=owned):
            return adapter_module.bounded_process([sys.executable, '-c', source], **kwargs)

    def test_actual_duplex_pipe_drains_before_large_stdin_write_finishes(self):
        data = b'i' * (1024 * 1024)
        source = "import os,sys; os.write(1,b'o'*80000); data=sys.stdin.buffer.read(); print(len(data),flush=True)"
        output = self.capture(source, data=data, timeout=3, output_limit=90000)
        self.assertEqual(output, b'o' * 80000 + b'1048576\n')
        self.assertEqual(self.processes[0].returncode, 0)

    def test_actual_excess_output_is_stopped_at_capture_bound_and_joined(self):
        with self.assertRaisesRegex(ValueError, 'output exceeds bound'):
            self.capture("import os\nwhile True: os.write(1,b'x'*65536)", timeout=3, output_limit=1024)
        self.assertIsNotNone(self.processes[0].returncode)

    def test_actual_pipe_deadline_kills_and_joins_owned_process(self):
        with self.assertRaises(subprocess.TimeoutExpired) as error:
            self.capture('import time; time.sleep(60)', timeout=0.2, output_limit=1024)
        self.assertLessEqual(len(error.exception.output or b''), 1024)
        self.assertIsNotNone(self.processes[0].returncode)

    def test_actual_valid_json_with_nonzero_exit_cannot_pass(self):
        with self.assertRaisesRegex(ValueError, 'SSH operation failed'):
            self.capture("import sys; print('{}'); sys.exit(7)", timeout=3, output_limit=1024)
        self.assertEqual(self.processes[0].returncode, 7)

    def test_repair_actual_stderr_is_bounded_drained_and_retained(self):
        with self.assertRaises(adapter_module.SSHOperationError) as raised:
            self.capture("import os,sys; os.write(2,b'e'*60000); raise PermissionError(13,'marker denied')", timeout=3)
        self.assertIn(b'PermissionError', raised.exception.stderr)
        self.assertLessEqual(len(raised.exception.stderr), adapter_module.MAX_STDERR)
        self.assertIsNotNone(self.processes[0].returncode)
        with self.assertRaisesRegex(ValueError, 'stderr exceeds bound'):
            self.capture("import os\nwhile True:os.write(2,b'e'*65536)", timeout=3)
        self.assertIsNotNone(self.processes[0].returncode)


class RemoteLifecyclePrograms(unittest.TestCase):
    """Actual EXECUTE program with a disposable runner, not packet/app proof.

    Only ordinary members of the original process group are exercised. Neither
    these fixtures nor the wrapper establish escaped-descendant containment.
    """
    def setUp(self):
        self.assertEqual(os.name, 'posix', 'actual lifecycle fixtures require Linux offload')
        self.assertTrue(hasattr(os, 'sched_getaffinity'), 'Linux affinity is required, never skip-pass')
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.snapshot = self.root / 'snapshot'
        self.slot = self.root / 'only-fixture-slot.lock'
        self.processes = []
        self.owned = None
        self.addCleanup(self.cleanup_processes)
        runner = r'''
import base64,json,os,pathlib,subprocess,sys,time,zlib
root=pathlib.Path(__file__).resolve().parents[2]
job=json.loads(base64.b64decode(sys.argv[1]))
child=subprocess.Popen([sys.executable,'-c','import time; time.sleep(60)'])
def birth(pid):return pathlib.Path('/proc/'+str(pid)+'/stat').read_text().rsplit(')',1)[1].split()[19]
(root/'lifecycle.json').write_text(json.dumps({'runner':os.getpid(),'runner_birth':birth(os.getpid()),'child':child.pid,'child_birth':birth(child.pid),'pgid':os.getpgrp()}))
if job['scope']=='timeout':time.sleep(60)
else:
 until=time.monotonic()+8
 while not (root/'release').exists():
  if time.monotonic()>until:raise TimeoutError('fixture release missing')
  time.sleep(0.01)
 child.terminate(); child.wait(timeout=2)
 binding={k:job[k] for k in ('cohort_id','attempt_id','job_sha256')}
 packet={'id':job['id'],**binding}
 evidence=root/'verification-results'
 (evidence/(job['id']+'-fixture.json.z')).write_bytes(zlib.compress(json.dumps(packet).encode()))
 print(json.dumps({'event':'validation_finished','job':job['id'],'node':'fixture-node',**binding}),flush=True)
'''
        filename = self.snapshot / adapter_module.RUNNER
        filename.parent.mkdir(parents=True)
        filename.write_text(runner)
        self.manifest = {'archive_sha256': 'a' * 64, 'files': {adapter_module.RUNNER: digest(filename.read_bytes())}}
        (self.snapshot / 'snapshot-manifest.json').write_text(json.dumps(self.manifest))

    @staticmethod
    def process_stat(pid):
        try:
            fields = Path('/proc/%d/stat' % pid).read_text().rsplit(')', 1)[1].split()
            return fields[0], fields[19]
        except (FileNotFoundError, ProcessLookupError):
            return None

    def cleanup_processes(self):
        # Signal only PIDs/PGIDs whose recorded procfs birth identity still
        # matches this fixture. No arbitrary global slot or process is touched.
        owned = self.owned
        if owned is None:
            try:
                owned = json.loads((self.root / 'spawned.json').read_text())
            except FileNotFoundError:
                pass
        if owned:
            for field in ('runner', 'child'):
                if field not in owned:
                    continue
                pid = owned[field]
                current = self.process_stat(pid)
                if current and current[1] == owned[field + '_birth']:
                    try:
                        if os.getpgid(pid) == owned['pgid']:
                            os.killpg(owned['pgid'], signal.SIGKILL)
                    except ProcessLookupError:
                        pass
        for process in self.processes:
            if process.poll() is None:
                try:
                    os.killpg(process.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
            process.communicate(timeout=3)

    def launch(self, task_id, mode='normal', deadline=5):
        job = {'id': task_id, 'scope': mode, 'cohort_id': 'fixture-lifecycle',
               'attempt_id': task_id + '-attempt-1', 'commands': [
                   {'argv': ['python3', '-m', 'unittest', '-v'], 'min_tests': 1}]}
        job['job_sha256'] = canonical_job_sha256(job)
        # Execute the exact remote program in a fresh interpreter. Redirect
        # only the fixed head marker/slot into this fixture's temporary tree;
        # source verification, resource limits, process groups and flock are real.
        harness = '''
import base64,json,os,pathlib,platform,subprocess
concrete=type(pathlib.Path('.')); actual_open=os.open; actual_spawn=subprocess.Popen
def path(value='.'):
 if str(value)=='/root/mscompute/gradio-terminal/studios.json':return concrete(%r)
 return concrete(value)
def opened(value,*args,**kwargs):
 if os.fspath(value)=='/tmp/omegavps-elastic-slot-'+str(os.getuid())+'.lock':value=%r
 return actual_open(value,*args,**kwargs)
def spawned(*args,**kwargs):
 p=actual_spawn(*args,**kwargs)
 birth=concrete('/proc/'+str(p.pid)+'/stat').read_text().rsplit(')',1)[1].split()[19]
 marker=concrete(%r); temporary=marker.with_suffix('.tmp')
 temporary.write_text(json.dumps({'runner':p.pid,'runner_birth':birth,'pgid':p.pid})); os.replace(temporary,marker)
 return p
pathlib.Path=path; os.open=opened; platform.node=lambda:'fixture-node'
subprocess.Popen=spawned
exec(compile(base64.b64decode(%r),'<actual-remote-EXECUTE>','exec'),{'__name__':'__fixture__'})
''' % (str(self.root / 'absent-head'), str(self.slot),
       str(self.root / 'spawned.json'),
       base64.b64encode(adapter_module.EXECUTE.encode()).decode())
        cpu = min(os.sched_getaffinity(0))
        args = [str(self.snapshot), base64.b64encode(canonical(job)).decode(), 'fixture-node',
                str(256 * MB), '15', json.dumps([cpu]), str(deadline),
                base64.b64encode(canonical(self.manifest)).decode(), base64.b64encode(b'null').decode(),
                guard_fixture(adapter_module.runtime_fingerprint(), 'fixture-node')]
        process = subprocess.Popen([sys.executable, '-c', harness, *args], cwd=self.root,
                                   stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                   stderr=subprocess.PIPE, start_new_session=True)
        self.processes.append(process)
        return process

    def started(self, process):
        until = time.monotonic() + 3
        marker = self.snapshot / 'lifecycle.json'
        while time.monotonic() < until:
            try:
                self.owned = json.loads(marker.read_text())
                self.assertEqual(self.owned['runner'], self.owned['pgid'])
                return self.owned
            except (FileNotFoundError, json.JSONDecodeError):
                if process.poll() is not None:
                    output, error = process.communicate(timeout=1)
                    self.fail('actual EXECUTE exited before fixture runner: %r %r' % (output, error))
                time.sleep(0.01)
        self.fail('actual EXECUTE did not start fixture runner within three seconds')

    def assert_slot(self, locked):
        import fcntl
        with self.slot.open('a+') as stream:
            if locked:
                with self.assertRaises(BlockingIOError):
                    fcntl.flock(stream.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
            else:
                fcntl.flock(stream.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
                fcntl.flock(stream.fileno(), fcntl.LOCK_UN)

    def result(self, process):
        output, error = process.communicate(timeout=9)
        self.assertEqual(process.returncode, 0, error.decode(errors='replace'))
        return json.loads(output.splitlines()[-1])

    def test_actual_normal_group_lifecycle_and_slot_contention(self):
        process = self.launch('normal')
        owned = self.started(process)
        self.assert_slot(True)
        contender = self.launch('contender')
        _, error = contender.communicate(timeout=3)
        self.assertNotEqual(contender.returncode, 0)
        self.assertIn(b'BlockingIOError', error)
        evidence = self.snapshot / 'verification-results'
        self.assertFalse((evidence / 'elastic-contender.started').exists())
        (self.snapshot / 'release').write_text('release')
        reply = self.result(process)
        terminal = json.loads((evidence / reply['terminal']).read_text())
        self.assertEqual(terminal['runner_pid'], owned['runner'])
        self.assertEqual(terminal['wrapper_pid'], process.pid)
        self.assertEqual(terminal['runner_exit'], 0)
        self.assertTrue(terminal['process_group_cleanup_confirmed'])
        self.assertEqual(terminal['cleanup_scope'], 'runner_process_group')
        self.assertEqual(terminal['descendant_containment'], 'NOT_ESTABLISHED')
        receipt = (evidence / terminal['receipt_name']).read_bytes()
        self.assertEqual(digest(receipt), terminal['receipt_sha256'])
        self.assertEqual(len(receipt), terminal['receipt_bytes'])
        self.assertEqual(terminal['event']['event'], 'validation_finished')
        with self.assertRaises(ProcessLookupError):
            os.killpg(owned['pgid'], 0)
        self.assertIsNone(self.process_stat(owned['child']))
        self.assert_slot(False)

    def test_actual_timeout_is_uncertain_and_slot_released_without_terminal_success(self):
        process = self.launch('timeout', mode='timeout', deadline=1)
        owned = self.started(process)
        self.assert_slot(True)
        reply = self.result(process)
        self.assertTrue(reply['uncertain'])
        self.assertEqual(reply['cleanup_scope'], 'runner_process_group')
        self.assertEqual(reply['descendant_containment'], 'NOT_ESTABLISHED')
        self.assertIs(type(reply['process_group_cleanup_confirmed']), bool)
        self.assertFalse((self.snapshot / 'verification-results/elastic-timeout.terminal.json').exists())
        # A non-reaping container PID 1 can leave a killed child as a zombie.
        # That is not executing work, and must not be upgraded to group absence.
        for field in ('runner', 'child'):
            state = self.process_stat(owned[field])
            self.assertTrue(state is None or state[0] == 'Z', (field, state))
        if reply['process_group_cleanup_confirmed']:
            with self.assertRaises(ProcessLookupError):
                os.killpg(owned['pgid'], 0)
        self.assert_slot(False)


if __name__ == '__main__':
    unittest.main()
