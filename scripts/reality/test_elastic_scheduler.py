"""Behavioural core tests. No shell/network/benchmarks; master runs this packet.

Injected capacity/receipt fixtures test state-machine contracts only. These are
not evidence of real cluster throughput, transport security, or app execution.
"""

import copy
from dataclasses import replace
import importlib.util
import inspect
import json
from pathlib import Path
import sys
import tempfile
import threading
import unittest
from unittest.mock import patch


SPEC = importlib.util.spec_from_file_location("elastic_scheduler", Path(__file__).with_name("elastic_scheduler.py"))
core = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = core
SPEC.loader.exec_module(core)
ARCHIVE = "a" * 64
FILES = {"scripts/reality/run_source_job.py": "b" * 64, "source/input.txt": "c" * 64}


def task(task_id="job", **kwargs):
    job = {"id": task_id, "scope": "immutable validation fixture", "commands": [{
        "argv": ["python3", "-m", "unittest"], "required_output": ["OK"],
        "forbidden_output": ["skipped"], "timeout_seconds": 10}]}
    return core.Task(id=task_id, job=job, archive_sha256=ARCHIVE, source_files=dict(FILES),
                     cpu_millis=kwargs.pop("cpu_millis", 1000), memory_bytes=kwargs.pop("memory_bytes", 1024), **kwargs)


def receipt(spec, worker, *, success=True):
    output, exit_code = ("OK", 0) if success else ("FAILED", 1)
    rows = [{"path": p, "sha256": sha} for p, sha in spec.source_files.items()]
    return {"validation_finished": {"event": "validation_finished", "job": spec.id,
        "node": "host-" + worker, "archive_sha256": spec.archive_sha256, "all_expected": success},
        "packet": {"schema": 1, "scope": spec.job["scope"], "id": spec.id,
            "node": "host-" + worker, "source": copy.deepcopy(rows),
            "final_source": copy.deepcopy(rows), "commands": [{"argv": spec.job["commands"][0]["argv"],
                "cwd": spec.job["commands"][0].get("cwd", "."),
                "exit_code": exit_code, "stdout": output, "stderr": "", "matches_expectation": success}],
            "all_expected": success}}


class Inspector:
    def __init__(self):
        self.calls, self.overrides = [], {}

    def inspect(self, target):
        self.calls.append(target)
        value = self.overrides.get(target.name)
        if isinstance(value, Exception):
            raise value
        return value or core.Capacity(4000, 8192, 4, "host-" + target.name,
                                      snapshots={ARCHIVE: dict(FILES)}, eligible=True)


class SchedulerTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.path = Path(self.temp.name) / "checkpoint.json"
        self.now, self.rows, self.transport = 1000.0, [], Inspector()
        self.limits = core.Limits(100000, 1024 * 1000, max_parallel=100, max_workers=100)
        self.scheduler = core.ElasticScheduler(self.path, lambda: self.rows, self.transport, self.limits,
                                              clock=lambda: self.now, lease_seconds=5, registry_ttl_seconds=20)

    def register(self, count):
        self.rows = [{"name": "node-%d" % i, "host": "node-%d%s" % (i, core.REGISTRY_SUFFIX)} for i in range(count)]
        return self.scheduler.rediscover()

    def complete(self, spec, worker="node-0", success=True):
        lease = self.scheduler.pull(worker)
        self.assertIsNotNone(lease)
        self.assertEqual(lease["task_id"], spec.id)
        self.assertIsNotNone(self.scheduler.start(worker, spec.id, lease["token"]))
        self.assertTrue(self.scheduler.finish(worker, spec.id, lease["token"], receipt(spec, worker, success=success)))
        return lease

    def test_zero_workers_queue_is_retained(self):
        self.scheduler.submit([task()])
        self.assertEqual(self.register(0), {})
        with self.assertRaises(core.Unauthorized):
            self.scheduler.pull("node-0")
        self.assertEqual(self.scheduler.snapshot()["tasks"]["job"]["state"], "PENDING")

    def test_one_worker_source_job_payload_and_completion(self):
        self.register(1)
        spec = task()
        self.scheduler.submit([spec])
        lease = self.complete(spec)
        self.assertEqual(lease["job"], spec.job)
        self.assertEqual(lease["snapshot_manifest"], {"archive_sha256": ARCHIVE, "files": FILES})
        state = self.scheduler.snapshot()
        self.assertEqual(state["tasks"][spec.id]["state"], "SUCCEEDED")
        self.assertEqual(state["reserved_slots"], 0)
        self.assertFalse(state["exactly_once_external"])

    def test_100_workers_independently_pull_with_global_budget(self):
        self.register(100)
        jobs = [task("job-%d" % i) for i in range(100)]
        self.scheduler.submit(jobs)
        leases = [self.scheduler.pull("node-%d" % i, steal_unstarted=False) for i in range(100)]
        self.assertTrue(all(leases))
        self.assertEqual(len({lease["task_id"] for lease in leases}), 100)
        self.assertEqual(self.scheduler.snapshot()["reserved_cpu_millis"], 100000)
        self.scheduler.submit([task("overflow")])
        self.assertIsNone(self.scheduler.pull("node-0", steal_unstarted=False))

    def test_late_registration_and_new_task_arrival(self):
        self.register(0)
        self.scheduler.submit([task("first")])
        self.register(1)
        self.complete(task("first"))
        self.scheduler.submit([task("later", priority=5)])
        self.assertEqual(self.scheduler.pull("node-0")["task_id"], "later")
        self.register(2)
        self.scheduler.submit([task("new-peer", priority=6)])
        self.assertEqual(self.scheduler.pull("node-1")["task_id"], "new-peer")

    def test_dependency_ready_then_priority_and_fifo(self):
        self.register(1)
        parent = task("parent", priority=1)
        child = task("child", priority=100, depends_on=("parent",))
        other = task("other", priority=2)
        self.scheduler.submit([parent, child, other, task("tie", priority=2)])
        self.complete(other)
        self.complete(task("tie", priority=2))
        self.complete(parent)
        self.assertEqual(self.scheduler.pull("node-0")["task_id"], "child")

    def test_unknown_dependency_and_cycles_rejected_atomically(self):
        for jobs in ([task("x", depends_on=("absent",))],
                     [task("x", depends_on=("y",)), task("y", depends_on=("x",))]):
            with self.assertRaises(ValueError):
                self.scheduler.submit(jobs)
            self.assertEqual(self.scheduler.snapshot()["tasks"], {})
        with self.assertRaises(ValueError):
            self.scheduler.submit([task("x", depends_on=("x",))])

    def test_duplicate_submission_is_idempotent_and_conflict_is_atomic(self):
        original = task()
        self.assertEqual(self.scheduler.submit([original, original]), ["job"])
        self.assertEqual(self.scheduler.submit([original]), [])
        with self.assertRaises(core.Conflict):
            self.scheduler.submit([task("new"), replace(original, priority=1)])
        self.assertNotIn("new", self.scheduler.snapshot()["tasks"])
        original.job["scope"] = "caller mutation"
        self.assertNotEqual(self.scheduler.snapshot()["tasks"]["job"]["spec"]["job"]["scope"], "caller mutation")

    def test_cpu_memory_and_slot_limits_reserve_unstarted_work(self):
        self.transport.overrides["node-0"] = core.Capacity(2000, 2048, 2, "host-node-0",
            snapshots={ARCHIVE: dict(FILES)}, eligible=True)
        self.register(1)
        self.scheduler.submit([task("a", memory_bytes=1536), task("b", memory_bytes=1024),
                               task("small", cpu_millis=500, memory_bytes=512)])
        self.assertEqual(self.scheduler.pull("node-0")["task_id"], "a")
        self.assertEqual(self.scheduler.pull("node-0")["task_id"], "small")
        self.assertIsNone(self.scheduler.pull("node-0"))
        self.assertEqual(self.scheduler.snapshot()["reserved_memory_bytes"], 2048)

    def test_ineligible_unknown_capacity_and_unstaged_source_do_not_run(self):
        self.register(3)
        self.transport.overrides["node-0"] = core.Capacity(4000, 8192, 4, "host-node-0", eligible=False)
        self.transport.overrides["node-1"] = OSError("capacity unavailable")
        self.transport.overrides["node-2"] = core.Capacity(4000, 8192, 4, "host-node-2", eligible=True)
        self.scheduler.rediscover()
        self.scheduler.submit([task()])
        for name in ("node-0", "node-1"):
            with self.assertRaises(core.Unauthorized):
                self.scheduler.pull(name)
        self.assertIsNone(self.scheduler.pull("node-2"))

    def test_registry_expiry_revocation_and_no_arbitrary_hosts(self):
        self.register(1)
        self.scheduler.submit([task()])
        lease = self.scheduler.pull("node-0")
        self.now += 21
        with self.assertRaises(core.RegistryUnavailable):
            self.scheduler.start("node-0", "job", lease["token"])
        calls = len(self.transport.calls)
        self.rows = [{"name": "intruder", "host": "public.example.com"}]
        with self.assertRaises(core.RegistryUnavailable):
            self.scheduler.rediscover()
        self.assertEqual(len(self.transport.calls), calls)
        self.assertEqual(self.scheduler.snapshot()["workers"], {})

    def test_registry_alias_rejected_before_inspection(self):
        self.rows = [{"name": "a", "host": "a" + core.REGISTRY_SUFFIX},
                     {"name": "b", "host": "a" + core.REGISTRY_SUFFIX}]
        with self.assertRaises(core.RegistryUnavailable):
            self.scheduler.rediscover()
        self.assertEqual(self.transport.calls, [])

    def test_distinct_registry_hosts_cannot_double_budget_one_physical_identity(self):
        capacity = core.Capacity(4000, 8192, 4, "same-physical-host", snapshots={ARCHIVE: FILES}, eligible=True)
        self.transport.overrides.update({"node-0": capacity, "node-1": capacity})
        status = self.register(2)
        self.scheduler.submit([task()])
        for worker in ("node-0", "node-1"):
            self.assertFalse(status[worker]["eligible"])
            with self.assertRaises(core.Unauthorized):
                self.scheduler.pull(worker)
        self.assertEqual(self.scheduler.snapshot()["reserved_slots"], 0)

    def test_unstarted_steal_fences_old_token_and_running_cannot_be_stolen(self):
        self.register(2)
        self.scheduler.submit([task()])
        old = self.scheduler.pull("node-0")
        new = self.scheduler.pull("node-1")
        self.assertNotEqual(old["token"], new["token"])
        self.assertIsNone(self.scheduler.start("node-0", "job", old["token"]))
        self.assertIsNotNone(self.scheduler.start("node-1", "job", new["token"]))
        self.assertIsNone(self.scheduler.pull("node-0"))
        self.assertEqual(self.scheduler.snapshot()["tasks"]["job"]["attempts"], 1)

    def test_lease_expiry_does_not_consume_execution_attempt(self):
        self.register(1)
        self.scheduler.submit([task()])
        old = self.scheduler.pull("node-0")
        self.now += 6
        new = self.scheduler.pull("node-0")
        self.assertNotEqual(old["token"], new["token"])
        self.assertEqual(new["attempt"], 1)
        self.assertEqual(self.scheduler.snapshot()["tasks"]["job"]["attempts"], 0)

    def test_duplicate_start_and_completion_do_not_double_charge(self):
        self.register(1)
        spec = task()
        self.scheduler.submit([spec])
        lease = self.scheduler.pull("node-0")
        first = self.scheduler.start("node-0", spec.id, lease["token"])
        self.now += 1
        second = self.scheduler.start("node-0", spec.id, lease["token"])
        self.assertEqual(first, second)
        evidence = receipt(spec, "node-0")
        self.assertTrue(self.scheduler.finish("node-0", spec.id, lease["token"], evidence))
        self.assertTrue(self.scheduler.finish("node-0", spec.id, lease["token"], evidence))
        changed = copy.deepcopy(evidence)
        changed["packet"]["extra"] = True
        with self.assertRaises(core.Conflict):
            self.scheduler.finish("node-0", spec.id, lease["token"], changed)
        self.assertEqual(self.scheduler.snapshot()["tasks"][spec.id]["attempts"], 1)

    def test_known_test_failure_is_terminal_and_blocks_dependents(self):
        self.register(1)
        spec = task(max_attempts=3, retry_safe=True)
        self.scheduler.submit([spec, task("dependent", depends_on=(spec.id,))])
        self.complete(spec, success=False)
        states = self.scheduler.snapshot()["tasks"]
        self.assertEqual(states[spec.id]["state"], "FAILED")
        self.assertEqual(states["dependent"]["state"], "BLOCKED")
        self.assertIsNone(self.scheduler.pull("node-0"))

    def test_retry_safe_worker_loss_is_attempt_bounded_and_late_result_fenced(self):
        self.register(1)
        spec = task(max_attempts=2, retry_safe=True)
        self.scheduler.submit([spec])
        first_token = None
        for attempt in (1, 2):
            lease = self.scheduler.pull("node-0")
            first_token = first_token or lease["token"]
            self.assertEqual(lease["attempt"], attempt)
            self.scheduler.start("node-0", spec.id, lease["token"])
            self.scheduler.worker_failed("node-0")
            self.scheduler.rediscover()
        self.assertFalse(self.scheduler.finish("node-0", spec.id, first_token, receipt(spec, "node-0")))
        self.assertEqual(self.scheduler.snapshot()["tasks"][spec.id]["state"], "FAILED")
        self.assertIsNone(self.scheduler.pull("node-0"))

    def test_non_retry_safe_loss_is_uncertain_not_exactly_once(self):
        self.register(1)
        self.scheduler.submit([task(max_attempts=8, retry_safe=False)])
        lease = self.scheduler.pull("node-0")
        self.scheduler.start("node-0", "job", lease["token"])
        self.scheduler.worker_failed("node-0")
        self.assertEqual(self.scheduler.snapshot()["tasks"]["job"]["state"], "UNCERTAIN")

    def test_started_timeout_retries_only_with_explicit_policy(self):
        self.register(1)
        self.scheduler.submit([task(timeout_seconds=2, max_attempts=2, retry_safe=True)])
        lease = self.scheduler.pull("node-0")
        self.scheduler.start("node-0", "job", lease["token"])
        self.now += 3
        self.scheduler.tick()
        second = self.scheduler.pull("node-0")
        self.assertEqual(second["attempt"], 2)
        self.assertNotEqual(lease["token"], second["token"])

    def test_removed_worker_identity_invalidates_lease(self):
        self.register(1)
        self.scheduler.submit([task()])
        lease = self.scheduler.pull("node-0")
        self.rows = []
        self.scheduler.rediscover()
        self.assertEqual(self.scheduler.snapshot()["tasks"]["job"]["state"], "PENDING")
        self.register(1)
        self.assertIsNone(self.scheduler.start("node-0", "job", lease["token"]))

    def test_capacity_shrink_before_start_releases_reservation(self):
        self.register(1)
        self.scheduler.submit([task(cpu_millis=2000)])
        lease = self.scheduler.pull("node-0")
        self.transport.overrides["node-0"] = core.Capacity(1000, 8192, 4, "host-node-0",
            snapshots={ARCHIVE: FILES}, eligible=True)
        self.scheduler.rediscover()
        self.assertIsNone(self.scheduler.start("node-0", "job", lease["token"]))
        self.assertEqual(self.scheduler.snapshot()["reserved_slots"], 0)

    def test_host_replacement_after_capacity_failure_invalidates_running_lease(self):
        self.register(1)
        self.scheduler.submit([task()])
        lease = self.scheduler.pull("node-0")
        self.scheduler.start("node-0", "job", lease["token"])
        self.transport.overrides["node-0"] = OSError("temporary inspection failure")
        self.scheduler.rediscover()
        self.assertEqual(self.scheduler.snapshot()["tasks"]["job"]["state"], "RUNNING")
        self.transport.overrides["node-0"] = core.Capacity(4000, 8192, 4, "replacement-host",
            snapshots={ARCHIVE: FILES}, eligible=True)
        self.scheduler.rediscover()
        self.assertEqual(self.scheduler.snapshot()["tasks"]["job"]["state"], "UNCERTAIN")
        self.assertFalse(self.scheduler.finish("node-0", "job", lease["token"], receipt(task(), "node-0")))

    def test_setup_failure_is_known_failure_without_false_success_or_retry(self):
        self.register(1)
        spec = task(max_attempts=2, retry_safe=True)
        self.scheduler.submit([spec])
        lease = self.scheduler.pull("node-0")
        self.scheduler.start("node-0", spec.id, lease["token"])
        evidence = receipt(spec, "node-0", success=False)
        evidence["packet"].update(setup_error="FileNotFoundError: required runtime absent", commands=[])
        del evidence["packet"]["final_source"]
        self.assertTrue(self.scheduler.finish("node-0", spec.id, lease["token"], evidence))
        self.assertEqual(self.scheduler.snapshot()["tasks"][spec.id]["state"], "FAILED")
        self.assertIsNone(self.scheduler.pull("node-0"))

    def test_partial_launch_failure_can_lack_per_command_verdict(self):
        self.register(1)
        spec = task()
        spec.job["commands"].append({"argv": ["missing-runtime"], "required_output": ["OK"]})
        self.scheduler.submit([spec])
        lease = self.scheduler.pull("node-0")
        self.scheduler.start("node-0", spec.id, lease["token"])
        evidence = receipt(spec, "node-0")
        evidence["validation_finished"]["all_expected"] = False
        evidence["packet"].update(setup_error="FileNotFoundError", all_expected=False)
        del evidence["packet"]["final_source"]
        del evidence["packet"]["commands"][0]["matches_expectation"]
        self.assertTrue(self.scheduler.finish("node-0", spec.id, lease["token"], evidence))
        self.assertEqual(self.scheduler.snapshot()["tasks"][spec.id]["state"], "FAILED")

    def test_command_timeout_is_a_terminal_validation_failure(self):
        self.register(1)
        spec = task()
        self.scheduler.submit([spec])
        lease = self.scheduler.pull("node-0")
        self.scheduler.start("node-0", spec.id, lease["token"])
        evidence = receipt(spec, "node-0", success=False)
        observed = evidence["packet"]["commands"][0]
        observed.update(exit_code=None, timed_out=True, stdout=None, stderr=None)
        del observed["cwd"]  # packet_worker omits cwd for TimeoutExpired records.
        self.assertTrue(self.scheduler.finish("node-0", spec.id, lease["token"], evidence))
        self.assertEqual(self.scheduler.snapshot()["tasks"][spec.id]["state"], "FAILED")

    def test_source_archive_node_and_command_evidence_are_bound(self):
        self.register(1)
        spec = task()
        self.scheduler.submit([spec])
        lease = self.scheduler.pull("node-0")
        self.scheduler.start("node-0", spec.id, lease["token"])
        mutations = [lambda r: r["validation_finished"].update(archive_sha256="f" * 64),
                     lambda r: r["packet"].update(node="relay-other-host"),
                     lambda r: r["packet"].update(scope="different source job"),
                     lambda r: r["packet"].update(schema=2),
                     lambda r: r["packet"]["final_source"][0].update(sha256="0" * 64),
                     lambda r: r["packet"]["commands"][0].update(argv=["different"]),
                     lambda r: r["packet"]["commands"][0].update(cwd="different-directory"),
                     lambda r: r["packet"]["commands"][0].update(stdout="OK (skipped)")]
        for mutate in mutations:
            bad = receipt(spec, "node-0")
            mutate(bad)
            with self.assertRaises(ValueError):
                self.scheduler.finish("node-0", spec.id, lease["token"], bad)
        self.assertEqual(self.scheduler.snapshot()["tasks"][spec.id]["state"], "RUNNING")

    def test_recovery_keeps_completed_ids_and_requeues_only_safe_started_work(self):
        self.register(1)
        done, running = task("done"), task("running", max_attempts=2, retry_safe=True)
        self.scheduler.submit([done, running])
        self.complete(done)
        lease = self.scheduler.pull("node-0")
        self.scheduler.start("node-0", running.id, lease["token"])
        recovered = core.ElasticScheduler.recover(self.path, lambda: self.rows, self.transport, clock=lambda: self.now)
        self.assertEqual(recovered.snapshot()["tasks"][done.id]["state"], "SUCCEEDED")
        with self.assertRaises(core.RegistryUnavailable):
            recovered.pull("node-0")
        recovered.rediscover()
        self.assertEqual(recovered.submit([done]), [])
        second = recovered.pull("node-0")
        self.assertEqual(second["attempt"], 2)
        self.assertFalse(recovered.finish("node-0", running.id, lease["token"], receipt(running, "node-0")))

    def test_recovery_of_unstarted_claim_does_not_consume_attempt(self):
        self.register(1)
        self.scheduler.submit([task()])
        old = self.scheduler.pull("node-0")
        recovered = core.ElasticScheduler.recover(self.path, lambda: self.rows, self.transport, clock=lambda: self.now)
        recovered.rediscover()
        new = recovered.pull("node-0")
        self.assertEqual(new["attempt"], 1)
        self.assertNotEqual(old["token"], new["token"])

    def test_recovery_of_unsafe_running_job_preserves_uncertainty(self):
        self.register(1)
        self.scheduler.submit([task(max_attempts=3)])
        lease = self.scheduler.pull("node-0")
        self.scheduler.start("node-0", "job", lease["token"])
        recovered = core.ElasticScheduler.recover(self.path, lambda: self.rows, self.transport, clock=lambda: self.now)
        recovered.rediscover()
        self.assertEqual(recovered.snapshot()["tasks"]["job"]["state"], "UNCERTAIN")
        self.assertIsNone(recovered.pull("node-0"))

    def test_recovery_of_last_attempt_cannot_issue_a_further_attempt(self):
        self.register(1)
        self.scheduler.submit([task(retry_safe=True, max_attempts=1)])
        lease = self.scheduler.pull("node-0")
        self.scheduler.start("node-0", "job", lease["token"])
        recovered = core.ElasticScheduler.recover(self.path, lambda: self.rows, self.transport, clock=lambda: self.now)
        recovered.rediscover()
        self.assertEqual(recovered.snapshot()["tasks"]["job"]["state"], "FAILED")
        self.assertIsNone(recovered.pull("node-0"))

    def test_recovery_rejects_checksummed_success_without_completion(self):
        self.scheduler.submit([task()])
        envelope = json.loads(self.path.read_text())
        envelope["data"]["tasks"]["job"].update(state="SUCCEEDED", attempts=1)
        envelope["sha256"] = core._sha(envelope["data"])
        self.path.write_text(json.dumps(envelope))
        previous = self.path.read_bytes()
        with self.assertRaises(ValueError):
            core.ElasticScheduler.recover(self.path, lambda: self.rows, self.transport)
        self.assertEqual(self.path.read_bytes(), previous)

    def test_checkpoint_replace_failure_preserves_old_file_and_fail_stops(self):
        previous = self.path.read_bytes()
        with patch.object(core.os, "replace", side_effect=OSError("injected atomic replacement failure")):
            with self.assertRaises(core.CheckpointError):
                self.scheduler.submit([task()])
        self.assertEqual(self.path.read_bytes(), previous)
        with self.assertRaises(core.CheckpointError):
            self.scheduler.rediscover()
        self.assertEqual(list(self.path.parent.glob(".checkpoint.json.*")), [])
        recovered = core.ElasticScheduler.recover(self.path, lambda: self.rows, self.transport, clock=lambda: self.now)
        self.assertEqual(recovered.snapshot()["tasks"], {})

    def test_corrupt_checkpoint_rejected_without_overwrite(self):
        envelope = json.loads(self.path.read_text())
        envelope["data"]["sequence"] = 99
        self.path.write_text(json.dumps(envelope))
        previous = self.path.read_bytes()
        with self.assertRaises(ValueError):
            core.ElasticScheduler.recover(self.path, lambda: self.rows, self.transport)
        self.assertEqual(self.path.read_bytes(), previous)

    def test_task_worker_and_parallel_bounds_are_independent(self):
        limits = core.Limits(4000, 8192, max_parallel=1, max_workers=1, max_tasks=2)
        limited = core.ElasticScheduler(self.path.parent / "limited.json", lambda: self.rows,
            self.transport, limits, clock=lambda: self.now)
        self.rows = [{"name": "node-%d" % i, "host": "node-%d%s" % (i, core.REGISTRY_SUFFIX)} for i in range(2)]
        with self.assertRaises(core.RegistryUnavailable):
            limited.rediscover()
        self.assertEqual(self.transport.calls, [])
        self.rows = self.rows[:1]
        limited.rediscover()
        limited.submit([task("a"), task("b")])
        self.assertIsNotNone(limited.pull("node-0"))
        self.assertIsNone(limited.pull("node-0"))
        with self.assertRaises(ValueError):
            limited.submit([task("c")])
        self.assertEqual(set(limited.snapshot()["tasks"]), {"a", "b"})
        yielded = []
        def oversized_batch():
            for i in range(100):
                yielded.append(i)
                yield task("extra-%d" % i)
        with self.assertRaises(ValueError):
            limited.submit(oversized_batch())
        self.assertEqual(yielded, [0, 1, 2])

    def test_global_memory_budget_is_enforced_across_distinct_workers(self):
        limited = core.ElasticScheduler(self.path.parent / "memory.json", lambda: self.rows, self.transport,
            core.Limits(100000, 2048, max_parallel=100), clock=lambda: self.now)
        self.rows = [{"name": "node-%d" % i, "host": "node-%d%s" % (i, core.REGISTRY_SUFFIX)} for i in range(3)]
        limited.rediscover()
        limited.submit([task("m%d" % i) for i in range(3)])
        self.assertIsNotNone(limited.pull("node-0", steal_unstarted=False))
        self.assertIsNotNone(limited.pull("node-1", steal_unstarted=False))
        self.assertIsNone(limited.pull("node-2", steal_unstarted=False))
        self.assertEqual(limited.snapshot()["reserved_memory_bytes"], 2048)

    def test_concurrent_pull_does_not_double_assign(self):
        self.register(2)
        self.scheduler.submit([task()])
        leases, errors = [], []
        def pull(worker):
            try:
                leases.append(self.scheduler.pull(worker, steal_unstarted=False))
            except Exception as error:
                errors.append(repr(error))
        threads = [threading.Thread(target=pull, args=("node-%d" % i,)) for i in range(2)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join(timeout=3)
            self.assertFalse(thread.is_alive())
        self.assertEqual(errors, [])
        self.assertEqual(len(leases), 2)
        self.assertEqual(sum(lease is not None for lease in leases), 1)
        self.assertEqual(self.scheduler.snapshot()["reserved_slots"], 1)

    def test_limits_and_malformed_jobs_are_rejected(self):
        for changes in ({"cpu_millis": 0}, {"memory_bytes": -1}, {"max_attempts": 9},
                        {"timeout_seconds": float("inf")}, {"retry_safe": "yes"}):
            with self.assertRaises(ValueError):
                self.scheduler.submit([replace(task(), **changes)])
        bad_job = copy.deepcopy(task().job)
        bad_job["commands"][0]["cwd"] = "../outside"
        with self.assertRaises(ValueError):
            self.scheduler.submit([replace(task(), job=bad_job)])
        with self.assertRaises(ValueError):
            self.scheduler.submit([task(cpu_millis=self.limits.cpu_millis + 1)])
        self.assertEqual(self.scheduler.snapshot()["tasks"], {})


class AdmissionFenceTests(unittest.TestCase):
    """Deterministic admission controls; no SSH, sleeps or external processes."""

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.now = 1000.0
        self.rows = [{"name": "node-%d" % i, "host": "node-%d%s" % (i, core.REGISTRY_SUFFIX)}
                     for i in range(2)]
        self.transport = Inspector()

    def make_scheduler(self, name, policy=True, *, registry=None, cpu_millis=4000):
        options = {"clock": lambda: self.now, "lease_seconds": 5, "registry_ttl_seconds": 20}
        # The same behavioral controls replay on the exact pre-policy source. There
        # they use its historical default and must fail admission assertions, not
        # fail setup on an unsupported keyword. API/binding tests below use the
        # keyword directly and are not part of that behavioral preimage control.
        if "stop_on_uncertain" in inspect.signature(core.ElasticScheduler).parameters:
            options["stop_on_uncertain"] = policy
        scheduler = core.ElasticScheduler(self.root / (name + ".json"),
            registry or (lambda: self.rows), self.transport,
            core.Limits(cpu_millis, 8192, max_parallel=4), **options)
        scheduler.rediscover()
        return scheduler

    def start_task(self, scheduler, worker, task_id):
        lease = scheduler.pull(worker, steal_unstarted=False)
        self.assertIsNotNone(lease)
        self.assertEqual(lease["task_id"], task_id)
        started = scheduler.start(worker, task_id, lease["token"])
        self.assertIsNotNone(started)
        return started

    def test_stop_on_uncertain_pull_expiry_property(self):
        for policy in (False, True):
            with self.subTest(policy=policy):
                scheduler = self.make_scheduler("pull-%s" % policy, policy, cpu_millis=2000)
                scheduler.submit([task("unsafe", cpu_millis=2000, timeout_seconds=2),
                                  task("next", cpu_millis=2000)])
                self.start_task(scheduler, "node-0", "unsafe")
                self.now += 3
                admitted = scheduler.pull("node-1", steal_unstarted=False)
                snapshot = scheduler.snapshot()
                self.assertEqual(snapshot["tasks"]["unsafe"]["state"], "UNCERTAIN")
                if policy:
                    self.assertIsNone(admitted, "expiry must fence new reservations in the same transaction")
                    self.assertEqual(snapshot["tasks"]["next"]["state"], "PENDING")
                    self.assertEqual(snapshot["reserved_slots"], 0)
                else:
                    self.assertEqual(admitted["task_id"], "next")
                    self.assertEqual(snapshot["tasks"]["next"]["state"], "LEASED")
                self.assertEqual(snapshot["tasks"]["next"]["attempts"], 0)

    def test_stop_on_uncertain_start_expiry_property(self):
        for policy in (False, True):
            with self.subTest(policy=policy):
                scheduler = self.make_scheduler("start-%s" % policy, policy)
                scheduler.submit([task("unsafe", cpu_millis=2000, timeout_seconds=2),
                                  task("next", cpu_millis=2000)])
                self.start_task(scheduler, "node-0", "unsafe")
                lease = scheduler.pull("node-1", steal_unstarted=False)
                self.assertEqual(lease["task_id"], "next")
                self.now += 3  # Running work expires; the five-second unstarted lease does not.
                started = scheduler.start("node-1", "next", lease["token"])
                snapshot = scheduler.snapshot()
                self.assertEqual(snapshot["tasks"]["unsafe"]["state"], "UNCERTAIN")
                if policy:
                    self.assertIsNone(started, "start must not execute a previously reserved task behind the fence")
                    self.assertEqual(snapshot["tasks"]["next"]["state"], "LEASED")
                    self.assertEqual(snapshot["tasks"]["next"]["attempts"], 0)
                else:
                    self.assertEqual(started["state"], "RUNNING")
                    self.assertEqual(snapshot["tasks"]["next"]["attempts"], 1)

    def test_stop_on_uncertain_revocation_serializes_with_pull(self):
        entered, release, attempting = threading.Event(), threading.Event(), threading.Event()
        armed = False

        def registry():
            if armed:
                entered.set()
                if not release.wait(3):
                    raise AssertionError("test did not release registry callback")
            return self.rows

        scheduler = self.make_scheduler("revocation", registry=registry, cpu_millis=2000)
        scheduler.submit([task("unsafe", cpu_millis=2000), task("next", cpu_millis=2000)])
        self.start_task(scheduler, "node-0", "unsafe")
        self.rows = self.rows[1:]
        armed = True
        results, errors = [], []

        def rediscover():
            try:
                scheduler.rediscover()
            except Exception as exc:
                errors.append(exc)

        def pull():
            attempting.set()
            try:
                results.append(scheduler.pull("node-1", steal_unstarted=False))
            except Exception as exc:
                errors.append(exc)

        discovery = threading.Thread(target=rediscover, daemon=True)
        admission = threading.Thread(target=pull, daemon=True)
        threads = []
        try:
            discovery.start()
            threads.append(discovery)
            self.assertTrue(entered.wait(3), "rediscovery must hold the core lock")
            admission.start()
            threads.append(admission)
            self.assertTrue(attempting.wait(3), "admission thread did not reach the core")
        finally:
            release.set()
            for thread in threads:
                thread.join(timeout=3)
        self.assertTrue(all(not thread.is_alive() for thread in threads), "core transaction did not finish")
        self.assertEqual(errors, [])
        self.assertEqual(results, [None], "revocation and subsequent admission must share the uncertainty fence")
        snapshot = scheduler.snapshot()
        self.assertEqual(snapshot["tasks"]["unsafe"]["state"], "UNCERTAIN")
        self.assertEqual(snapshot["tasks"]["next"]["state"], "PENDING")
        self.assertEqual(snapshot["reserved_slots"], 0)

    def test_active_namespace_survives_failed_inspection_property(self):
        for started in (False, True):
            with self.subTest(started=started):
                self.transport.overrides.clear()
                scheduler = self.make_scheduler("namespace-%s" % started, policy=False)
                scheduler.submit([task("owner"), task("next")])
                lease = scheduler.pull("node-0", steal_unstarted=False)
                if started:
                    self.assertIsNotNone(scheduler.start("node-0", "owner", lease["token"]))
                self.transport.overrides["node-0"] = OSError("bounded inspection failure")
                self.transport.overrides["node-1"] = core.Capacity(4000, 8192, 4, "host-node-0",
                    snapshots={ARCHIVE: dict(FILES)}, eligible=True)
                discovered = scheduler.rediscover()
                self.assertFalse(discovered["node-1"]["eligible"],
                    "a failed inspection must not release the active lease namespace to an alias")
                self.assertEqual(discovered["node-1"]["blocked"], "duplicate execution namespace identity")
                with self.assertRaises(core.Unauthorized):
                    scheduler.pull("node-1", steal_unstarted=False)
                self.assertEqual(scheduler.snapshot()["tasks"]["owner"]["state"],
                                 "RUNNING" if started else "PENDING")
                self.transport.overrides.clear()

    def test_policy_is_checkpoint_bound_and_recovery_rejects_mismatch_before_writing(self):
        path = self.root / "bound.json"
        scheduler = core.ElasticScheduler(path, lambda: self.rows, self.transport,
            core.Limits(4000, 8192), clock=lambda: self.now, stop_on_uncertain=True)
        scheduler.rediscover()
        scheduler.submit([task("unsafe"), task("next")])
        self.start_task(scheduler, "node-0", "unsafe")
        previous = path.read_bytes()
        with self.assertRaisesRegex(ValueError, "policy mismatch"):
            core.ElasticScheduler.recover(path, lambda: self.rows, self.transport,
                                         clock=lambda: self.now, stop_on_uncertain=False)
        self.assertEqual(path.read_bytes(), previous)
        recovered = core.ElasticScheduler.recover(path, lambda: self.rows, self.transport,
                                                 clock=lambda: self.now)
        self.assertIs(recovered.snapshot()["stop_on_uncertain"], True)
        recovered.rediscover()
        self.assertEqual(recovered.snapshot()["tasks"]["unsafe"]["state"], "UNCERTAIN")
        self.assertIsNone(recovered.pull("node-1", steal_unstarted=False))
        again = core.ElasticScheduler.recover(path, lambda: self.rows, self.transport,
                                             clock=lambda: self.now, stop_on_uncertain=True)
        self.assertIs(again.snapshot()["stop_on_uncertain"], True)

    def test_legacy_checkpoint_remains_permissive_and_cannot_silently_upgrade(self):
        scheduler = self.make_scheduler("legacy", policy=False)
        envelope = json.loads(scheduler.path.read_text())
        envelope["data"].pop("stop_on_uncertain", None)
        envelope["sha256"] = core._sha(envelope["data"])
        scheduler.path.write_text(json.dumps(envelope), encoding="utf-8")
        previous = scheduler.path.read_bytes()
        with self.assertRaisesRegex(ValueError, "policy mismatch"):
            core.ElasticScheduler.recover(scheduler.path, lambda: self.rows, self.transport,
                                         clock=lambda: self.now, stop_on_uncertain=True)
        self.assertEqual(scheduler.path.read_bytes(), previous)
        recovered = core.ElasticScheduler.recover(scheduler.path, lambda: self.rows, self.transport,
                                                 clock=lambda: self.now)
        self.assertIs(recovered.snapshot()["stop_on_uncertain"], False)

    def test_policy_requires_exact_boolean_without_changing_checkpoint_on_rejection(self):
        for index, invalid in enumerate((None, 0, 1, "true", [], {})):
            with self.subTest(invalid=invalid):
                path = self.root / ("invalid-%d.json" % index)
                with self.assertRaises(ValueError):
                    core.ElasticScheduler(path, lambda: self.rows, self.transport,
                        core.Limits(4000, 8192), stop_on_uncertain=invalid)
                self.assertFalse(path.exists())
        scheduler = self.make_scheduler("invalid-recovery")
        for invalid in (0, 1, "true", [], {}):
            with self.subTest(recovery=invalid):
                previous = scheduler.path.read_bytes()
                with self.assertRaises(ValueError):
                    core.ElasticScheduler.recover(scheduler.path, lambda: self.rows, self.transport,
                                                 stop_on_uncertain=invalid)
                self.assertEqual(scheduler.path.read_bytes(), previous)
        envelope = json.loads(scheduler.path.read_text())
        envelope["data"]["stop_on_uncertain"] = "true"
        envelope["sha256"] = core._sha(envelope["data"])
        scheduler.path.write_text(json.dumps(envelope), encoding="utf-8")
        previous = scheduler.path.read_bytes()
        with self.assertRaises(ValueError):
            core.ElasticScheduler.recover(scheduler.path, lambda: self.rows, self.transport)
        self.assertEqual(scheduler.path.read_bytes(), previous)

    def test_running_ack_and_completion_remain_usable_behind_uncertain_fence(self):
        scheduler = self.make_scheduler("acknowledgement")
        unsafe, active = task("unsafe"), task("active")
        scheduler.submit([unsafe, active, task("pending")])
        self.start_task(scheduler, "node-0", "unsafe")
        started = self.start_task(scheduler, "node-1", "active")
        scheduler.worker_failed("node-0", "unconfirmed cleanup")
        self.assertEqual(scheduler.start("node-1", "active", started["token"]), started)
        self.assertTrue(scheduler.finish("node-1", "active", started["token"], receipt(active, "node-1")))
        self.assertIsNone(scheduler.pull("node-1", steal_unstarted=False))
        snapshot = scheduler.snapshot()
        self.assertEqual(snapshot["tasks"]["active"]["attempts"], 1)
        self.assertEqual(snapshot["tasks"]["active"]["state"], "SUCCEEDED")
        self.assertEqual(snapshot["tasks"]["pending"]["state"], "PENDING")

    def test_retry_safe_loss_does_not_trip_uncertain_fence(self):
        scheduler = self.make_scheduler("retry-safe")
        spec = task("retry", retry_safe=True, max_attempts=2, timeout_seconds=2)
        scheduler.submit([spec])
        first = self.start_task(scheduler, "node-0", "retry")
        self.now += 3
        second = self.start_task(scheduler, "node-1", "retry")
        self.assertEqual(second["attempt"], 2)
        self.assertNotEqual(first["token"], second["token"])
        self.assertFalse(scheduler.finish("node-0", "retry", first["token"], receipt(spec, "node-0")))
        self.assertTrue(scheduler.finish("node-1", "retry", second["token"], receipt(spec, "node-1")))
        self.assertEqual(scheduler.snapshot()["tasks"]["retry"]["state"], "SUCCEEDED")


if __name__ == "__main__":
    unittest.main()
