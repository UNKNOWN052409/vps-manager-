"""Reference tests; each revised source packet must be verified via ms-offload.

Pure protocol/selection tests model messages. LocalTransportTests launch real
subprocess workers and inspect results and exits, but do not exercise SSH, WAN
failure, independent physical ownership, or external side-effect commit semantics.
"""

import asyncio
import base64
import copy
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import random
import tempfile
import threading
import time
import unittest
from unittest import mock


MODULE_PATH = Path(__file__).with_name("architecture_experiment.py")
SPEC = importlib.util.spec_from_file_location("architecture_reference", MODULE_PATH)
experiment = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(experiment)


def small_workload(identifier="test", tasks=24, rounds=32, payload_bytes=128, hot=None):
    definition = {"id": identifier, "tasks": tasks, "rounds": rounds,
                  "payload_bytes": payload_bytes, "seed": 196613}
    if identifier == "locality":
        definition.update(partitions=8, hot_partition_tasks=tasks if hot is None else hot)
    return experiment.make_workload(definition)


def central_request(workload, count=1, lease="unit:1", mode="H1"):
    tasks = []
    for specification in workload["tasks"][:count]:
        payload = workload["inputs"][specification["input"]]
        tasks.append(dict(specification, payload=base64.b64encode(payload).decode("ascii")))
    return {"op": "execute", "mode": mode, "tasks": tasks, "inputs": {}, "lease": lease}


def namespace_identity(slot=0):
    """Typed synthetic namespace observations with an intentionally cloned machine ID."""
    return experiment.execution_identity(
        "fixture-%d" % slot, hashlib.sha256(b"cloned-image-machine-id").hexdigest(),
        hashlib.sha256(b"fixture-shared-boot").hexdigest(),
        hashlib.sha256(("fixture-cgroup-%d" % slot).encode()).hexdigest(),
        {name: {"device": 4, "inode": 10000 + index * 100 + slot}
         for index, name in enumerate(experiment.NAMESPACE_NAMES)})


def selection_context():
    """Pinned synthetic provenance, never an observed registry or benchmark."""
    names = ["fixture-peer-%d" % slot for slot in range(4)]
    registry = {name: {"ts_host": "fixture-node-%d" % slot} for slot, name in enumerate(names)}
    plan = experiment.build_plan("ssh", {"id": "architecture-01"}, names, registry)
    workloads = {}
    for definition in experiment.WORKLOADS:
        workload = experiment.make_workload(definition)
        workloads[definition["id"]] = {
            "expected_tasks": len(workload["tasks"]), "taskset_sha256": workload["taskset_sha256"],
            "inputs_sha256": workload["inputs_sha256"], "oracle_output_sha256": "a" * 64,
        }
    hosts = {name: namespace_identity(slot) for slot, name in enumerate(names)}
    return plan, workloads, hosts


def selection_record(condition, workload, replicate, rate=100.0, context=None):
    """Synthetic selection evidence only; not a timing or infrastructure sample."""
    plan, workloads, hosts = context or selection_context()
    sample_index = experiment.execution_schedule(plan).index((replicate, workload, condition))
    count = workloads[workload]["expected_tasks"]
    identities = {str(slot): copy.deepcopy(hosts[target["name"]]) for slot, target in enumerate(plan["targets"])}
    return {
        "condition": condition, "workload": workload, "replicate": replicate, "fault": None,
        "run_id": "%032x" % sample_index, "sample_index": sample_index,
        "source_sha256": plan["source_sha256"], "plan_sha256": plan["plan_sha256"],
        "registration_sha256": plan["registration_sha256"],
        "taskset_sha256": workloads[workload]["taskset_sha256"],
        "inputs_sha256": workloads[workload]["inputs_sha256"],
        "transport": "ssh", "expected_tasks": count, "completed_unique_tasks": count,
        "mismatch_count": 0, "missing_task_ids": [], "errors": [], "cancel_requested": False,
        "output_sha256": "a" * 64, "oracle_output_sha256": "a" * 64,
        "makespan_seconds": count / rate, "verified_tasks_per_second": rate,
        "attempts_observed": [1], "peak_inflight_tasks": 32,
        "cleanup_confirmed": True,
        "cleanup": [{"confirmed": True, "started": True, "exit_code": 0, "worker_slot": slot,
                     "execution_namespace_id": identities[str(slot)]["execution_namespace_id"],
                     "machine_id_sha256": identities[str(slot)]["machine_id_sha256"],
                     "identity_fingerprint_sha256": identities[str(slot)]["fingerprint_sha256"]}
                    for slot in range(4)],
        "execution_identities": identities,
        "execution_namespace_ids": {slot: identity["execution_namespace_id"] for slot, identity in identities.items()},
        "machine_id_hashes": {slot: identity["machine_id_sha256"] for slot, identity in identities.items()},
        "observed_execution_namespace_count": len({identity["execution_namespace_id"] for identity in identities.values()}),
        "observed_machine_id_count": len({identity["machine_id_sha256"] for identity in identities.values()}),
        "identity_scope": experiment.EXECUTION_IDENTITY_SCOPE, "physical_ownership": "UNKNOWN",
        "eligible_outputs": True,
    }


def selection_rows(h2=(100.0, 100.0, 100.0), h3=(100.0, 100.0, 100.0)):
    context = selection_context()
    rates = {"H1": (100.0,) * 3, "H2": h2, "H3": h3}
    return [selection_record(condition, workload, replicate,
                             rates[condition][context[0]["workload_order"].index(workload)], context)
            for replicate, workload, condition in experiment.execution_schedule(context[0])]


def filled_pipe():
    """A real bounded pipe with an open, non-reading consumer."""
    read_fd, write_fd = os.pipe()
    try:
        os.set_blocking(write_fd, False)
        for size, attempts in ((65536, 256), (1, 65536)):
            for _ in range(attempts):
                try:
                    os.write(write_fd, b"x" * size)
                except BlockingIOError:
                    break
            else:
                raise AssertionError("pipe did not apply backpressure within the bounded fill")
        return read_fd, write_fd
    except BaseException:
        os.close(read_fd)
        os.close(write_fd)
        raise


class RegistrationAndPlanTests(unittest.TestCase):
    def test_import_has_no_worker_or_cli_side_effects(self):
        module = importlib.util.module_from_spec(SPEC)
        with mock.patch.object(asyncio, "create_subprocess_exec") as spawn, mock.patch("builtins.print") as output:
            SPEC.loader.exec_module(module)
        spawn.assert_not_called()
        output.assert_not_called()

    def test_preregistration_bytes_are_pinned(self):
        filename = MODULE_PATH.resolve().parents[2] / "audit/reality/experiments.json"
        registration = experiment.load_registration(filename)
        self.assertEqual(registration["prune_rule"], experiment.PRUNE_RULE)
        with tempfile.TemporaryDirectory() as directory:
            changed = Path(directory) / "registration.json"
            changed.write_bytes(filename.read_bytes() + b"\n")
            with self.assertRaises(ValueError):
                experiment.load_registration(changed)

    def test_registry_selection_drops_unselected_and_secret_fields(self):
        names = ["peer-%d" % index for index in range(4)]
        rows = [{"name": name, "ts_host": "node-%d" % index, "password": "SECRET-CANARY",
                 "unrelated": {"private_key": "SECRET-CANARY"}} for index, name in enumerate(names)]
        rows.append({"name": "unselected", "ts_host": "bad host", "token": "SECRET-CANARY"})
        selected = experiment.registry_targets({"studios": rows}, names)
        self.assertEqual([row["name"] for row in selected], names)
        self.assertTrue(all(set(row) == {"name", "host"} for row in selected))
        self.assertNotIn("SECRET-CANARY", json.dumps(selected))
        self.assertEqual(selected[0]["host"], "node-0.tail42abc9.ts.net")
        keyed = {row["name"]: {"ts_host": row["ts_host"]} for row in rows[:4]}
        self.assertEqual(experiment.registry_targets(keyed, names), selected)

    def test_registry_rejects_alias_missing_duplicate_and_unsafe_targets(self):
        names = ["peer-%d" % index for index in range(4)]
        original = {name: {"ts_host": "node-%d" % index} for index, name in enumerate(names)}
        for host in ("node-0", "node;echo BAD", "--option", "other.example.com", "x\ny"):
            document = copy.deepcopy(original)
            document[names[1]]["ts_host"] = host
            with self.subTest(host=host), self.assertRaises(ValueError):
                experiment.registry_targets(document, names)
        with self.assertRaises(ValueError):
            experiment.registry_targets(original, names[:3])
        with self.assertRaises(ValueError):
            experiment.registry_targets(original, names[:3] + [names[0]])
        del original[names[-1]]
        with self.assertRaises(ValueError):
            experiment.registry_targets(original, names)
        rows = [{"name": names[0], "ts_host": "first"}, {"name": names[0], "ts_host": "second"}]
        with self.assertRaises(ValueError):
            experiment.registry_targets(rows, names)

    def test_plan_rejects_rehashed_budget_workload_or_source_changes(self):
        registration = {"id": "architecture-01"}
        plan = experiment.build_plan("local", registration)
        experiment.validate_plan(plan, registration)
        for field in ("limits", "workloads", "source_sha256", "targets"):
            modified = copy.deepcopy(plan)
            if field == "limits":
                modified[field]["max_attempts"] = 100
            elif field == "workloads":
                modified[field][0]["tasks"] = 1
            elif field == "targets":
                modified[field][0]["name"] = "replacement"
            else:
                modified[field] = "0" * 64
            modified["plan_sha256"] = experiment.object_hash({key: value for key, value in modified.items() if key != "plan_sha256"})
            with self.subTest(field=field), self.assertRaises(ValueError):
                experiment.validate_plan(modified, registration)
        plan["limits"]["max_attempts"] = 100
        plan["workloads"][0]["tasks"] = 1
        self.assertEqual(experiment.LIMITS["max_attempts"], 3)
        self.assertEqual(experiment.WORKLOADS[0]["tasks"], 96)

    def test_schedule_is_exactly_three_rotations_of_fixed_workloads(self):
        plan = experiment.build_plan("local", {"id": "architecture-01"})
        schedule = experiment.execution_schedule(plan)
        self.assertEqual(len(schedule), 27)
        for rep, order in enumerate((("H1", "H2", "H3"), ("H2", "H3", "H1"), ("H3", "H1", "H2"))):
            for workload in ("cpu", "rpc", "locality"):
                self.assertEqual([condition for r, w, condition in schedule if (r, w) == (rep, workload)], list(order))

    def test_ssh_argv_uses_installed_identity_fixed_user_port_and_host(self):
        argv = experiment.worker_argv("ssh", {"name": "p", "host": "registered.tail42abc9.ts.net"})
        self.assertEqual(argv[:7], ["ssh", "-T", "-p", "2222", "-l", "ms-terminal", "-o"])
        self.assertIn("BatchMode=yes", argv)
        self.assertIn("StrictHostKeyChecking=yes", argv)
        self.assertNotIn("-i", argv)
        self.assertEqual(argv[-2], "registered.tail42abc9.ts.net")
        self.assertTrue(argv[-1].startswith("exec python3 -u -c "))
        with self.assertRaises(ValueError):
            experiment.worker_argv("ssh", {"host": "unregistered.example.com"})


class ExecutionIdentityTests(unittest.TestCase):
    def test_cloned_machine_ids_allow_distinct_execution_namespaces(self):
        identities = [namespace_identity(slot) for slot in range(4)]
        self.assertEqual(len({row["machine_id_sha256"] for row in identities}), 1)
        self.assertEqual(len({row["execution_namespace_id"] for row in identities}), 4)
        experiment.validate_namespace_peers(identities, namespace_identity(9))
        record = selection_record("H1", "cpu", 0)
        self.assertEqual(record["observed_machine_id_count"], 1)
        self.assertTrue(experiment.record_is_eligible(record))

    def test_same_namespace_aliases_reject_despite_other_fingerprint_differences(self):
        original = namespace_identity()
        alias = experiment.execution_identity("different-label", "b" * 64, original["boot_id_sha256"],
                                              "c" * 64, copy.deepcopy(original["namespaces"]))
        self.assertNotEqual(alias["fingerprint_sha256"], original["fingerprint_sha256"])
        self.assertEqual(alias["execution_namespace_id"], original["execution_namespace_id"])
        with self.assertRaises(experiment.ProtocolError):
            experiment.validate_namespace_peers([original, alias, namespace_identity(2), namespace_identity(3)],
                                                 namespace_identity(9))
        with self.assertRaises(experiment.ProtocolError):
            experiment.validate_namespace_peers([namespace_identity(slot) for slot in range(4)], alias)

    def test_typed_identity_rejects_tampering_unknown_fields_and_oversized_values(self):
        for change in ("bool_inode", "negative_device", "missing_namespace", "extra_namespace", "extra_field",
                       "hostname_bound", "bad_hash", "forged_key", "forged_fingerprint", "physical_claim",
                       "false_unavailable", "schema_bool"):
            identity = namespace_identity()
            if change == "bool_inode":
                identity["namespaces"]["pid"]["inode"] = True
            elif change == "negative_device":
                identity["namespaces"]["pid"]["device"] = -1
            elif change == "missing_namespace":
                del identity["namespaces"]["net"]
            elif change == "extra_namespace":
                identity["namespaces"]["future"] = {"device": 4, "inode": 1}
            elif change == "extra_field":
                identity["credential"] = "MUST-NOT-LOG"
            elif change == "hostname_bound":
                identity["hostname"] = "x" * 254
            elif change == "bad_hash":
                identity["boot_id_sha256"] = "invalid"
            elif change == "forged_key":
                identity["execution_namespace_id"] = "a" * 64
            elif change == "forged_fingerprint":
                identity["fingerprint_sha256"] = "a" * 64
            elif change == "physical_claim":
                identity["physical_ownership"] = "PROVEN"
            elif change == "false_unavailable":
                identity["unavailable"] = ["machine_id"]
            else:
                identity["schema"] = True
            with self.subTest(change=change), self.assertRaises(experiment.ProtocolError):
                experiment.validate_execution_identity(identity, require_complete=True)

    def test_missing_measurements_are_explicit_and_ssh_fails_closed(self):
        for missing in ("machine_id", "boot_id", "cgroup", "pid"):
            identity = namespace_identity()
            namespaces = copy.deepcopy(identity["namespaces"])
            values = [identity["machine_id_sha256"], identity["boot_id_sha256"], identity["cgroup_sha256"]]
            if missing == "pid":
                namespaces["pid"] = None
            else:
                values[("machine_id", "boot_id", "cgroup").index(missing)] = None
            measured = experiment.execution_identity(identity["hostname"], *values, namespaces)
            self.assertEqual(measured["unavailable"], ["namespace:pid" if missing == "pid" else missing])
            experiment.validate_execution_identity(measured)
            if missing in ("boot_id", "pid"):
                self.assertIsNone(measured["execution_namespace_id"])
            else:
                self.assertEqual(measured["execution_namespace_id"], identity["execution_namespace_id"])
            with self.subTest(missing=missing), self.assertRaises(experiment.ProtocolError):
                experiment.validate_execution_identity(measured, require_complete=True)

    def test_process_restarts_do_not_change_execution_identity(self):
        identity = namespace_identity()
        with mock.patch.object(experiment, "measured_execution_identity", return_value=identity), \
                mock.patch.object(experiment.os, "getpid", side_effect=[100, 200]):
            first, second = experiment.host_identity(), experiment.host_identity()
        self.assertNotEqual(first["pid"], second["pid"])
        self.assertEqual(first["execution"], second["execution"])
        self.assertNotIn("pid", identity)

    def test_namespace_recreation_or_boot_change_requires_new_pinning(self):
        original = namespace_identity()
        for change in ("inode", "boot"):
            namespaces = copy.deepcopy(original["namespaces"])
            boot = original["boot_id_sha256"]
            if change == "inode":
                namespaces["pid"]["inode"] += 1
            else:
                boot = "d" * 64
            changed = experiment.execution_identity(original["hostname"], original["machine_id_sha256"], boot,
                                                    original["cgroup_sha256"], namespaces)
            with self.subTest(change=change):
                self.assertNotEqual(changed["execution_namespace_id"], original["execution_namespace_id"])

    def test_bounded_measurement_probes_hash_only_fixed_paths(self):
        reads, stats = [], []

        def read(filename, maximum):
            reads.append((filename, maximum))
            return {"/etc/machine-id": b"1" * 32 + b"\n",
                    "/proc/sys/kernel/random/boot_id": b"12345678-1234-1234-1234-123456789abc\n",
                    "/proc/self/cgroup": b"2:cpu:/bounded/path\n1:memory:/bounded/path\n"}[filename]

        def stat(filename):
            stats.append(filename)
            return mock.Mock(st_dev=4, st_ino=9000 + len(stats))

        with mock.patch.object(experiment, "read_bounded", side_effect=read), \
                mock.patch.object(experiment.os, "stat", side_effect=stat), \
                mock.patch.object(experiment.socket, "gethostname", return_value="bounded-host"):
            identity = experiment.measured_execution_identity()
        experiment.validate_execution_identity(identity, require_complete=True)
        self.assertEqual(reads, [("/etc/machine-id", 256), ("/proc/sys/kernel/random/boot_id", 256),
                                ("/proc/self/cgroup", experiment.MAX_CGROUP_BYTES)])
        self.assertEqual(stats, ["/proc/self/ns/" + name for name in experiment.NAMESPACE_NAMES])
        self.assertLess(len(experiment.canonical(identity)), experiment.MAX_IDENTITY_BYTES)
        self.assertNotIn("/bounded/path", json.dumps(identity))
        self.assertEqual(identity["physical_ownership"], "UNKNOWN")

    def test_unreadable_oversized_or_malformed_probes_report_unavailable(self):
        for failure in (OSError("unavailable"), ValueError("too large"), None):
            with mock.patch.object(experiment, "read_bounded", side_effect=failure, return_value=b"malformed"), \
                    mock.patch.object(experiment.os, "stat", side_effect=OSError("unavailable")), \
                    mock.patch.object(experiment.socket, "gethostname", return_value="bounded-host"):
                identity = experiment.measured_execution_identity()
            with self.subTest(failure=type(failure).__name__):
                self.assertIsNone(identity["execution_namespace_id"])
                self.assertEqual(len(identity["unavailable"]), 3 + len(experiment.NAMESPACE_NAMES))
                with self.assertRaises(experiment.ProtocolError):
                    experiment.validate_execution_identity(identity, require_complete=True)

    def test_worker_metadata_is_typed_before_hello_is_logged(self):
        identity = {"execution": namespace_identity(), "pid": 42, "python": [3, 12, 0],
                    "cpu_quota": {"measured": True, "mode": "cgroup_v1", "quota_cpus": 2.0}, "affinity_cpus": 2}
        experiment.validate_worker_identity(identity, "ssh")
        for modification in ({"pid": True}, {"python": [3, 12, False]}, {"credential": "MUST-NOT-LOG"},
                             {"cpu_quota": {"measured": True, "mode": "cgroup_v1", "quota_cpus": float("nan")}},
                             {"cpu_quota": {"measured": False, "mode": "unavailable", "quota_cpus": None}}):
            with self.subTest(modification=modification), self.assertRaises(experiment.ProtocolError):
                experiment.validate_worker_identity(dict(identity, **modification), "ssh")


class TaskAndProtocolTests(unittest.TestCase):
    @unittest.skipUnless(os.name == "posix", "real nonblocking pipe contract is tested on the Linux head")
    def test_real_blocked_output_times_out_and_observes_cancellation(self):
        read_fd, write_fd = filled_pipe()
        stop = threading.Event()
        try:
            before = time.monotonic()
            with self.assertRaises(TimeoutError):
                experiment.write_worker_frame(write_fd, b"blocked", stop, 0.05)
            self.assertLess(time.monotonic() - before, 2.0)
            stop.set()
            before = time.monotonic()
            with self.assertRaises(BrokenPipeError):
                experiment.write_worker_frame(write_fd, b"cancelled", stop, 1.0)
            self.assertLess(time.monotonic() - before, 1.0)
        finally:
            os.close(write_fd)
            os.close(read_fd)

    def test_independent_oracle_agrees_over_seeded_payload_nonce_round_cases(self):
        generator = random.Random(251)
        for index in range(40):
            payload = generator.randbytes(generator.randrange(0, 2049))
            nonce = generator.randrange(2 ** 63)
            rounds = generator.randrange(1, 513)
            task = {"id": "vector-%d" % index, "input": experiment.digest_bytes(payload),
                    "nonce": nonce, "rounds": rounds, "partition": 0}
            workload = {"tasks": [task], "inputs": {task["input"]: payload}}
            expected = experiment.oracle_outputs(workload)[task["id"]]
            self.assertEqual(experiment.task_digest(payload, nonce, rounds), expected)
            with mock.patch.object(experiment, "task_digest", side_effect=AssertionError("oracle used worker")):
                self.assertEqual(experiment.oracle_outputs(workload)[task["id"]], expected)

    def test_one_round_vector_and_deterministic_workload_identity(self):
        payload, nonce = b"reference-vector", 0x1020304
        expected = hashlib.sha256(hashlib.sha256(payload + nonce.to_bytes(8, "big")).digest() + b"\0" * 4).hexdigest()
        self.assertEqual(experiment.task_digest(payload, nonce, 1), expected)
        for definition in experiment.WORKLOADS:
            first, second = experiment.make_workload(definition), experiment.make_workload(definition)
            self.assertEqual(first, second)
            self.assertEqual(first["taskset_sha256"], experiment.object_hash(first["tasks"]))
        locality = experiment.make_workload(experiment.WORKLOADS[2])
        self.assertEqual(sum(row["partition"] == 0 for row in locality["tasks"]), 96)
        self.assertEqual(len(locality["inputs"]), 8)

    def test_validation_rejects_bool_wrong_hash_invalid_integer_and_payload(self):
        workload = small_workload(tasks=1)
        original = workload["tasks"][0]
        for field, value in (("id", []), ("input", "not-a-hash"), ("nonce", True),
                             ("nonce", -1), ("rounds", 0), ("rounds", experiment.MAX_ROUNDS + 1),
                             ("partition", 1.5)):
            task = dict(original, **{field: value})
            with self.subTest(field=field, value=value), self.assertRaises(experiment.ProtocolError):
                experiment.validate_specification(task)
        for data, key in (("!!", original["input"]), (base64.b64encode(b"wrong").decode(), original["input"]),
                          (base64.b64encode(b"x" * (experiment.MAX_INPUT_BYTES + 1)).decode(), "0" * 64)):
            with self.assertRaises(experiment.ProtocolError):
                experiment.decode_payload(data, key)

    def test_workload_bounds_reject_before_unbounded_allocation(self):
        for field, value in (("tasks", 257), ("tasks", -1), ("payload_bytes", 1048577), ("rounds", 120001)):
            definition = {"id": "test", "tasks": 1, "payload_bytes": 1, "rounds": 1, "seed": 1}
            definition[field] = value
            with self.subTest(field=field), self.assertRaises(ValueError):
                experiment.make_workload(definition)

    def test_whole_chunk_validated_before_any_computation(self):
        workload = small_workload(tasks=2)
        message = central_request(workload, count=2, mode="H2")
        message["tasks"][1]["rounds"] = True
        emitted = []
        with mock.patch.object(experiment, "task_digest") as compute:
            with self.assertRaises(experiment.ProtocolError):
                experiment.WorkerState().execute(message, emitted.append, lambda: False)
        compute.assert_not_called()
        self.assertEqual(emitted, [])
        message["tasks"][1]["id"] = []
        with self.assertRaises(experiment.ProtocolError):
            experiment.WorkerState().prepare(message)

    def test_live_state_replay_suppresses_compute_and_conflicting_ids(self):
        state, workload = experiment.WorkerState(), small_workload(tasks=1)
        message, emitted = central_request(workload), []
        with mock.patch.object(experiment, "task_digest", wraps=experiment.task_digest) as compute:
            state.execute(message, emitted.append, lambda: False)
            state.execute(dict(message, lease="unit:2"), emitted.append, lambda: False)
        self.assertEqual(compute.call_count, 1)
        results = [row for row in emitted if row["kind"] == "task_result"]
        self.assertEqual([row["executed"] for row in results], [True, False])
        self.assertEqual([row["rounds"] for row in results], [32, 0])
        self.assertEqual(results[0]["digest"], results[1]["digest"])
        changed = copy.deepcopy(message)
        changed["tasks"][0]["nonce"] += 1
        with self.assertRaises(experiment.ProtocolError):
            state.prepare(changed)

    def test_cache_evicts_within_bound_and_requires_real_matching_data(self):
        state, first_key = experiment.WorkerState(), None
        for index in range(10):
            payload = bytes([index]) * experiment.MAX_INPUT_BYTES
            key = experiment.digest_bytes(payload)
            first_key = key if first_key is None else first_key
            task = {"id": "cache-%d" % index, "input": key, "nonce": index, "rounds": 1, "partition": 0}
            state.prepare({"op": "execute", "mode": "H3", "tasks": [task],
                           "inputs": {key: base64.b64encode(payload).decode()}})
            self.assertLessEqual(state.cache_bytes, experiment.MAX_CACHE_BYTES)
        self.assertNotIn(first_key, state.inputs)
        missing = {"id": "missing", "input": first_key, "nonce": 0, "rounds": 1, "partition": 0}
        with self.assertRaises(experiment.ProtocolError):
            state.prepare({"op": "execute", "mode": "H3", "tasks": [missing]})

    def test_cancelled_cpu_task_stops_before_finishing(self):
        checks = []
        def cancelled():
            checks.append(True)
            return len(checks) == 2
        with self.assertRaises(experiment.ExperimentCancelled):
            experiment.task_digest(b"bounded", 0, experiment.MAX_ROUNDS, cancelled)
        self.assertEqual(len(checks), 2)

    def test_chunk_queues_cover_every_task_once_under_seeded_worker_orders(self):
        workload = small_workload("locality", tasks=80, hot=64)
        expected = {row["id"] for row in workload["tasks"]}
        for condition in experiment.CONDITIONS:
            queues, seen = experiment.ChunkQueues(condition, workload), []
            generator = random.Random(311)
            for _ in range(1000):
                chunk, victim = queues.take(generator.randrange(4), set())
                if chunk is None:
                    if not queues.central and not any(queues.queues):
                        break
                    continue
                self.assertLessEqual(len(chunk), 1 if condition == "H1" else 8)
                seen.extend(row["id"] for row in chunk)
                if victim is not None:
                    self.assertEqual(condition, "H3")
            self.assertEqual(set(seen), expected)
            self.assertEqual(len(seen), len(expected))

    def test_locality_steal_moves_only_unleased_chunks(self):
        workload = small_workload("locality", tasks=24, hot=24)
        queues = experiment.ChunkQueues("H3", workload)
        leased, _ = queues.take(0, set())
        stolen, victim = queues.take(1, set())
        self.assertEqual(victim, 0)
        self.assertTrue({row["id"] for row in leased}.isdisjoint(row["id"] for row in stolen))
        self.assertEqual(len(queues.queues[0]), 1)


class SelectionTests(unittest.TestCase):
    def setUp(self):
        self.plan, self.expected_workloads, self.expected_hosts = selection_context()

    def select(self, rows):
        return experiment.prune(rows, self.plan, self.expected_workloads, self.expected_hosts)

    def test_cloned_machine_ids_do_not_change_registered_prune_thresholds(self):
        rows = selection_rows(h2=(115.0, 115.0, 90.0))
        self.assertTrue(all(row["observed_execution_namespace_count"] == 4 and row["observed_machine_id_count"] == 1
                            and row["physical_ownership"] == "UNKNOWN" for row in rows))
        self.assertEqual(self.select(rows)["qualified"], ["H2"])

    def test_prune_rejects_same_namespace_aliases_with_different_fingerprints(self):
        plan, workloads, hosts = selection_context()
        first, second = plan["targets"][0]["name"], plan["targets"][1]["name"]
        original = hosts[first]
        hosts[second] = experiment.execution_identity("different-endpoint", "b" * 64, original["boot_id_sha256"],
                                                     "c" * 64, copy.deepcopy(original["namespaces"]))
        rows = [selection_record(condition, workload, replicate, 200.0, (plan, workloads, hosts))
                for replicate, workload, condition in experiment.execution_schedule(plan)]
        self.assertTrue(all(not experiment.record_is_eligible(row) for row in rows))
        result = experiment.prune(rows, plan, workloads, hosts)
        self.assertEqual(result["decision"], "incomparable_samples")
        self.assertEqual(result["qualified"], [])
        self.assertIsNone(result["preferred"])

    def test_prune_rejects_changed_observation_even_when_namespace_key_is_stable(self):
        rows = selection_rows(h2=(200.0, 200.0, 200.0))
        target = rows[1]
        identity = target["execution_identities"]["0"]
        target["execution_identities"]["0"] = experiment.execution_identity(
            identity["hostname"], identity["machine_id_sha256"], identity["boot_id_sha256"], "d" * 64,
            copy.deepcopy(identity["namespaces"]))
        self.assertEqual(target["execution_identities"]["0"]["execution_namespace_id"], identity["execution_namespace_id"])
        target["cleanup"][0]["identity_fingerprint_sha256"] = target["execution_identities"]["0"]["fingerprint_sha256"]
        self.assertTrue(experiment.record_is_eligible(target))
        self.assertIsNone(self.select(rows)["preferred"])
        self.assertEqual(self.select(rows)["decision"], "incomparable_samples")

    def test_exact_fifteen_percent_and_ten_percent_boundaries_qualify(self):
        result = self.select(selection_rows(h2=(115.0, 115.0, 90.0)))
        self.assertEqual(result["qualified"], ["H2"])
        self.assertEqual(result["preferred"], "H2")
        self.assertEqual(result["prune_rule"], experiment.PRUNE_RULE)

    def test_one_improved_workload_or_excess_regression_retains_H1(self):
        for h2 in ((114.999, 115.0, 100.0), (200.0, 200.0, 89.999)):
            with self.subTest(h2=h2):
                result = self.select(selection_rows(h2=h2))
                self.assertEqual(result["qualified"], [])
                self.assertEqual(result["preferred"], "H1")

    def test_median_ignores_single_speed_outlier(self):
        rows = selection_rows()
        outlier = next(row for row in rows if (row["condition"], row["workload"], row["replicate"]) == ("H2", "cpu", 0))
        outlier.update(verified_tasks_per_second=1000000.0, makespan_seconds=outlier["expected_tasks"] / 1000000.0)
        self.assertEqual(self.select(rows)["medians"]["H2"]["cpu"], 100.0)
        self.assertEqual(self.select(rows)["preferred"], "H1")

    def test_false_success_flags_cannot_override_missing_or_bad_evidence(self):
        for modification in ({"missing_task_ids": ["missing"]}, {"mismatch_count": 1},
                             {"output_sha256": "b" * 64}, {"cleanup_confirmed": False},
                             {"attempts_observed": [4]}, {"peak_inflight_tasks": 65},
                             {"makespan_seconds": 91.0}, {"verified_tasks_per_second": float("nan")},
                             {"cancel_requested": True}, {"errors": ["failure"]}):
            rows = selection_rows(h2=(200.0, 200.0, 200.0))
            target = next(row for row in rows if row["condition"] == "H2")
            target.update(modification, eligible_outputs=True)
            with self.subTest(modification=modification):
                self.assertIn("H2", self.select(rows)["rejected"])
        rows = selection_rows(h2=(200.0, 200.0, 200.0))
        target = next(row for row in rows if row["condition"] == "H2")
        target["cleanup"][0]["confirmed"] = False
        self.assertIn("H2", self.select(rows)["rejected"])

    def test_missing_replicate_local_transport_and_alias_hosts_are_rejected(self):
        rows = selection_rows()
        rows.pop(0)
        self.assertIsNone(self.select(rows)["preferred"])
        rows = selection_rows()
        for row in rows:
            row["transport"] = "local"
        self.assertEqual(set(self.select(rows)["rejected"]), set(experiment.CONDITIONS))
        row = selection_record("H2", "cpu", 0)
        row["execution_namespace_ids"] = {str(index): "a" * 64 for index in range(4)}
        self.assertFalse(experiment.record_is_eligible(row))

    def test_both_qualify_without_inventing_a_tiebreak(self):
        result = self.select(selection_rows(h2=(120.0, 120.0, 100.0), h3=(130.0, 130.0, 100.0)))
        self.assertEqual(result["qualified"], ["H2", "H3"])
        self.assertIsNone(result["preferred"])
        self.assertEqual(result["decision"], "both_qualify_no_preregistered_tiebreak")

    def test_prune_rejects_missing_or_mixed_source_plan_and_registration(self):
        for field in ("source_sha256", "plan_sha256", "registration_sha256"):
            for missing in (False, True):
                rows = selection_rows(h2=(200.0, 200.0, 200.0))
                if missing:
                    del rows[1][field]
                else:
                    rows[1][field] = "0" * 64
                with self.subTest(field=field, missing=missing):
                    result = self.select(rows)
                    self.assertEqual(result["qualified"], [])
                    self.assertIsNone(result["preferred"])
                    self.assertEqual(result["decision"], "incomparable_samples")

    def test_prune_rejects_consistent_rates_for_changed_tasks_or_workload_hashes(self):
        for field in ("expected_tasks", "taskset_sha256", "inputs_sha256", "oracle_output_sha256"):
            for missing in (False, True):
                rows = selection_rows(h2=(200.0, 200.0, 200.0))
                target = rows[1]
                if missing:
                    del target[field]
                elif field == "expected_tasks":
                    target.update(expected_tasks=1, completed_unique_tasks=1, makespan_seconds=1 / 200.0)
                    self.assertTrue(experiment.record_is_eligible(target))
                else:
                    target[field] = "0" * 64
                    if field == "oracle_output_sha256":
                        target["output_sha256"] = "0" * 64
                with self.subTest(field=field, missing=missing):
                    result = self.select(rows)
                    self.assertEqual(result["qualified"], [])
                    self.assertIsNone(result["preferred"])

    def test_prune_rejects_changed_or_swapped_target_execution_identity_map(self):
        for change in ("new_identity", "swap_slots", "missing_slot", "false_count", "physical_claim"):
            rows = selection_rows(h2=(200.0, 200.0, 200.0))
            target = rows[1]
            if change == "new_identity":
                target["execution_identities"]["0"] = namespace_identity(9)
            elif change == "swap_slots":
                target["execution_identities"]["0"], target["execution_identities"]["1"] = target["execution_identities"]["1"], target["execution_identities"]["0"]
            elif change == "missing_slot":
                del target["execution_identities"]["0"]
            elif change == "false_count":
                target["observed_execution_namespace_count"] = 20
            else:
                target["physical_ownership"] = "PROVEN"
            with self.subTest(change=change):
                self.assertIsNone(self.select(rows)["preferred"])
                self.assertEqual(self.select(rows)["qualified"], [])

    def test_prune_rejects_reordered_or_reused_sample_evidence(self):
        for change in ("row_order", "sample_index", "run_id", "duplicate_row", "fault"):
            rows = selection_rows(h2=(200.0, 200.0, 200.0))
            if change == "row_order":
                rows[0], rows[1] = rows[1], rows[0]
            elif change == "sample_index":
                rows[1]["sample_index"] = 0
            elif change == "run_id":
                rows[1]["run_id"] = rows[0]["run_id"]
            elif change == "duplicate_row":
                rows[1] = copy.deepcopy(rows[0])
            else:
                rows[1]["fault"] = "interrupt_once"
            with self.subTest(change=change):
                result = self.select(rows)
                self.assertEqual(set(result["rejected"]), set(experiment.CONDITIONS))
                self.assertIsNone(result["preferred"])

    def test_prune_validates_expected_contract_against_pinned_plan(self):
        for change in ("plan_hash", "plan_source", "expected_tasks", "expected_inputs", "expected_hosts"):
            plan, workloads, hosts = selection_context()
            if change == "plan_hash":
                plan["plan_sha256"] = "0" * 64
            elif change == "plan_source":
                plan["source_sha256"] = "0" * 64
                plan["plan_sha256"] = experiment.object_hash({key: value for key, value in plan.items() if key != "plan_sha256"})
            elif change == "expected_tasks":
                workloads["cpu"]["expected_tasks"] = 1
            elif change == "expected_inputs":
                workloads["cpu"]["inputs_sha256"] = "0" * 64
            else:
                del hosts[plan["targets"][0]["name"]]
            with self.subTest(change=change):
                result = experiment.prune(selection_rows(h2=(200.0, 200.0, 200.0)), plan, workloads, hosts)
                self.assertEqual(result["qualified"], [])
                self.assertIsNone(result["preferred"])


class ModeledConfirmationTests(unittest.IsolatedAsyncioTestCase):
    async def test_ssh_client_exit_without_worker_bye_cannot_confirm_cleanup(self):
        for code in (0, 76, 255, -15):
            with self.subTest(local_client_exit_code=code):
                peer = experiment.PeerRPC("ssh", {"name": "modeled-pinned-target"}, 0,
                                          b"", "model", experiment.Events(io.StringIO()))
                peer.process = mock.Mock(returncode=code, pid=123)
                peer.process.wait = mock.AsyncMock(return_value=code)
                peer.receive = mock.AsyncMock(side_effect=experiment.WorkerInterrupted())
                cleanup = await peer.close(cancel=True)
                self.assertTrue(cleanup["local_child_exited"])
                self.assertFalse(cleanup["bye_seen"])
                self.assertFalse(cleanup["remote_exit_confirmed"])
                self.assertFalse(cleanup["confirmed"])
                record = selection_record("H2", "cpu", 0)
                record["cleanup"][0] = cleanup
                record["cleanup_confirmed"] = True
                self.assertFalse(experiment.record_is_eligible(record))

    async def test_stale_lease_and_out_of_scope_result_rejected_before_acceptance(self):
        workload = small_workload(tasks=1)
        for response in ({"kind": "task_result", "lease": "stale", "task_id": workload["tasks"][0]["id"]},
                         {"kind": "task_result", "lease": "current", "task_id": "outside-scope"}):
            stream = io.StringIO()
            peer = experiment.PeerRPC("local", {"name": "modeled"}, 0, b"", "model", experiment.Events(stream))
            peer.send = mock.AsyncMock()
            peer.receive = mock.AsyncMock(return_value=response)
            observe = mock.Mock()
            with self.subTest(response=response), self.assertRaises(experiment.ProtocolError):
                await peer.chunk("H1", workload["tasks"], workload["inputs"], "current", asyncio.Event(), observe)
            observe.assert_not_called()
            if response["lease"] == "stale":
                self.assertIn("stale_confirmation_rejected", stream.getvalue())


class LocalTransportTests(unittest.IsolatedAsyncioTestCase):
    """Actual OS subprocesses and pipe RPC; workers share one execution namespace tuple."""

    async def asyncSetUp(self):
        self.stream = io.StringIO()
        self.events = experiment.Events(self.stream)
        self.plan = experiment.build_plan("local", {"id": "architecture-01"})

    def records(self):
        return [json.loads(line) for line in self.stream.getvalue().splitlines()]

    async def condition(self, condition, workload=None, **kwargs):
        workload = workload or small_workload()
        return await experiment.run_condition(self.plan, condition, workload,
                                               experiment.oracle_outputs(workload), self.events, **kwargs)

    def assert_cleanup(self, record):
        self.assertTrue(record["cleanup_confirmed"], record)
        started = [row for row in record["cleanup"] if row["started"]]
        self.assertTrue(all(row["local_child_exited"] and row["confirmed"] for row in started))
        self.assertTrue(all(row["exit_code"] is not None for row in started))
        self.assertEqual({row["worker_slot"] for row in record["cleanup"]}, set(range(4)))

    async def test_all_conditions_verify_outputs_raw_evidence_and_child_exits(self):
        for condition in experiment.CONDITIONS:
            with self.subTest(condition=condition):
                record = await self.condition(condition)
                self.assertTrue(record["eligible_outputs"], record)
                self.assertEqual(record["output_sha256"], record["oracle_output_sha256"])
                self.assertEqual(record["completed_unique_tasks"], 24)
                self.assertEqual(sum(row["accepted"] for row in record["per_worker"].values()), 24)
                self.assertEqual(record["observed_execution_namespace_count"], 1)
                self.assertEqual(record["identity_scope"], experiment.EXECUTION_IDENTITY_SCOPE)
                self.assertEqual(record["physical_ownership"], "UNKNOWN")
                self.assertNotIn("physical_host_count", record)
                self.assertEqual(len(record["execution_identities"]), 4)
                self.assertEqual(record["source_sha256"], self.plan["source_sha256"])
                self.assertEqual(record["registration_sha256"], experiment.REGISTRATION_SHA256)
                self.assertGreater(record["stdin_bytes_queued"], record["input_payload_bytes"])
                self.assertGreater(record["stdout_bytes_read"], 0)
                self.assertGreater(record["makespan_seconds"], 0)
                self.assertLessEqual(record["peak_inflight_tasks"], 4 if condition == "H1" else 32)
                self.assertEqual(record["child_exit_codes"], [0] * 4)
                self.assert_cleanup(record)
                messages = [row for row in self.records() if row.get("run_id") == record["run_id"]]
                hellos = [row for row in messages if row["event"] == "worker_hello"]
                self.assertEqual(len({row["child_pid"] for row in hellos}), 4)
                leases = [row["lease"] for row in messages if row["event"] == "lease_granted"]
                self.assertEqual(len(leases), len(set(leases)))
                self.assertTrue(all("wall_time_ns" in row and "monotonic_ns" in row for row in messages))

    async def test_h3_real_queued_steals_reduce_repeated_input_transfers(self):
        workload = small_workload("locality", tasks=64, hot=64)
        h1 = await self.condition("H1", workload)
        h3 = await self.condition("H3", workload)
        self.assertTrue(h1["eligible_outputs"] and h3["eligible_outputs"])
        self.assertEqual(h1["output_sha256"], h3["output_sha256"])
        self.assertEqual(h1["input_payload_bytes"], 64 * 128)
        self.assertLessEqual(h3["input_payload_bytes"], 4 * 128)
        steals = [row for row in self.records() if row["event"] == "queued_chunk_stolen" and row["run_id"] == h3["run_id"]]
        self.assertTrue(steals)
        self.assertTrue(all(row["mechanism"] == "central_mediated_unleased_queue_steal" for row in steals))

    async def test_real_interruption_retries_same_target_and_suppresses_duplicates(self):
        for condition in experiment.CONDITIONS:
            with self.subTest(condition=condition):
                record = await self.condition(condition, fault="interrupt_once")
                self.assertTrue(record["eligible_outputs"], record)
                self.assertEqual(record["retries"], 1)
                self.assertGreaterEqual(record["duplicates_suppressed"], 1)
                self.assertIn(75, record["child_exit_codes"])
                self.assertEqual(max(record["attempts_observed"]), 2)
                self.assert_cleanup(record)
                worker_rows = [row for row in self.records()
                               if row.get("run_id") == record["run_id"] and "worker_id" in row]
                self.assertEqual({row["worker_id"] for row in worker_rows}, set(range(4)))
                for row in worker_rows:
                    with self.subTest(event=row["event"], worker_id=row["worker_id"]):
                        self.assertIn("target", row)
                        self.assertEqual(row["target"], self.plan["targets"][row["worker_id"]]["name"])
                slot_zero = [row for row in worker_rows if row["worker_id"] == 0]
                self.assertTrue({"worker_hello", "lease_granted", "task_observed",
                                 "worker_interrupted", "worker_cleanup"} <= {row["event"] for row in slot_zero})
                hellos = [index for index, row in enumerate(slot_zero) if row["event"] == "worker_hello"]
                cleanup = next(index for index, row in enumerate(slot_zero) if row["event"] == "worker_cleanup")
                self.assertEqual(len(hellos), 2)
                self.assertLess(hellos[0], cleanup)
                self.assertLess(cleanup, hellos[1])
                first, second = slot_zero[hellos[0]]["identity"], slot_zero[hellos[1]]["identity"]
                self.assertNotEqual(first["pid"], second["pid"])
                self.assertEqual(first["execution"], second["execution"])
                self.assertEqual({row["target"] for row in slot_zero}, {self.plan["targets"][0]["name"]})

    async def test_real_repeated_interruption_stops_after_three_attempts(self):
        for condition in experiment.CONDITIONS:
            with self.subTest(condition=condition):
                record = await self.condition(condition, fault="interrupt_always")
                self.assertFalse(record["eligible_outputs"])
                self.assertTrue(record["errors"])
                self.assertEqual(record["retries"], 2)
                self.assertEqual(max(record["attempts_observed"]), 3)
                self.assertEqual(record["child_exit_codes"].count(75), 3)
                self.assert_cleanup(record)

    async def test_real_cancellation_after_output_cleans_all_children(self):
        for condition in experiment.CONDITIONS:
            with self.subTest(condition=condition):
                record = await self.condition(condition, fault="cancel_after_result")
                self.assertTrue(record["cancel_requested"])
                self.assertTrue(record["cancellation_observed"])
                self.assertGreaterEqual(record["completed_unique_tasks"], 1)
                self.assertFalse(record["eligible_outputs"])
                self.assert_cleanup(record)

    async def test_real_duplicate_frames_are_not_accepted_twice(self):
        record = await self.condition("H2", fault="duplicate_results")
        self.assertTrue(record["eligible_outputs"], record)
        self.assertGreaterEqual(record["duplicates_suppressed"], 1)
        self.assertEqual(record["completed_unique_tasks"], 24)
        self.assertEqual(sum(row["accepted"] for row in record["per_worker"].values()), 24)
        self.assert_cleanup(record)

    async def test_real_rpc_replay_and_invalid_inputs(self):
        for operation in (experiment.idempotency_stress, experiment.invalid_input_stress):
            result = await operation(self.plan, self.events)
            with self.subTest(case=result["case"]):
                self.assertTrue(all(result["checks"].values()), result)
                self.assertEqual(result["cleanup"]["exit_code"], 0)

    @unittest.skipUnless(os.name == "posix", "blocked subprocess stdout is tested on the Linux head")
    async def test_real_worker_exits_when_stdout_consumer_stops_reading(self):
        read_fd, write_fd = filled_pipe()
        process = None
        before = time.monotonic()
        try:
            process = await asyncio.create_subprocess_exec(
                *experiment.worker_argv("local", self.plan["targets"][0]),
                stdin=asyncio.subprocess.PIPE, stdout=write_fd, stderr=asyncio.subprocess.PIPE)
            os.close(write_fd)
            write_fd = None
            source = experiment.source_bytes()
            bootstrap = {"source": source.decode("utf-8"), "source_sha256": experiment.digest_bytes(source),
                         "run_id": "blocked-output", "worker_id": 0}
            process.stdin.write(experiment.canonical(bootstrap) + b"\n")
            await asyncio.wait_for(process.stdin.drain(), 2.0)
            code = await asyncio.wait_for(process.wait(), experiment.WORKER_WRITE_SECONDS + 3.0)
            stderr = await asyncio.wait_for(process.stderr.read(4096), 1.0)
            self.assertEqual(code, 76, stderr)
            self.assertEqual(stderr, b"")
            self.assertLess(time.monotonic() - before, experiment.WORKER_WRITE_SECONDS + 4.0)
        finally:
            if process is not None:
                if process.returncode is None:
                    process.kill()
                    await asyncio.wait_for(process.wait(), 2.0)
                process.stdin.close()
            if write_fd is not None:
                os.close(write_fd)
            os.close(read_fd)

    async def test_partial_start_failure_cancels_pending_starts_and_reaps_children(self):
        original = experiment.PeerRPC.start
        ready, parked, cancelled = asyncio.Event(), set(), set()

        async def fail_after_other_starts(peer):
            if peer.slot == 0:
                await ready.wait()
                raise OSError("injected startup failure")
            await original(peer)
            parked.add(peer.slot)
            if len(parked) == 3:
                ready.set()
            try:
                await asyncio.Event().wait()
            finally:
                cancelled.add(peer.slot)

        with mock.patch.object(experiment.PeerRPC, "start", fail_after_other_starts):
            record = await self.condition("H2")
        self.assertIn("OSError", record["errors"])
        self.assertFalse(record["eligible_outputs"])
        self.assertEqual(cancelled, {1, 2, 3})
        self.assertEqual(sum(row["started"] for row in record["cleanup"]), 3)
        self.assert_cleanup(record)

    async def test_pre_cancelled_condition_launches_no_child(self):
        cancelled = asyncio.Event()
        cancelled.set()
        with mock.patch.object(asyncio, "create_subprocess_exec") as spawn:
            record = await self.condition("H3", external_cancel=cancelled)
        spawn.assert_not_called()
        self.assertTrue(record["cancellation_observed"])
        self.assertFalse(record["eligible_outputs"])
        self.assertEqual(record["cleanup"], [])


if __name__ == "__main__":
    unittest.main()
