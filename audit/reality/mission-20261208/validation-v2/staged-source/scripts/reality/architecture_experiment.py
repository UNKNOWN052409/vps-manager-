#!/usr/bin/env python3
"""Bounded architecture-01 reference experiment; execution is opt-in.

The controller is intended to run on the head through ms-offload. It never
selects replacement peers. Local transport exercises real subprocess pipes,
not a distributed cluster. H3 implements centrally mediated stealing of queued,
unleased chunks, not decentralized stealing or migration of running work.

Only names and ts_host are selected from the authorized head's registry. SSH
uses the installed identity; neither registry contents, environment, keys nor
raw SSH stderr are included in output. Pipe byte counts exclude SSH overhead.
"""

import argparse
import asyncio
import base64
import collections
import hashlib
import json
import math
import os
from pathlib import Path
import queue
import re
import shlex
import signal
import socket
import statistics
import sys
import threading
import time
import uuid


REGISTRATION_SHA256 = "015e3288f1ca524881f23dcc4c11d500af04eba889b05ce75b2e56f429a67127"
REGISTRY_PATH = Path("/root/mscompute/gradio-terminal/studios.json")
SSH_USER = "ms-terminal"
SSH_PORT = 2222
SSH_SUFFIX = ".tail42abc9.ts.net"
CONDITIONS = ("H1", "H2", "H3")
WORKERS = 4
CHUNK_SIZE = 8
MAX_TASKS = 256
MAX_INFLIGHT = 64
MAX_INPUT_BYTES = 1048576
MAX_FRAME_BYTES = 12 * 1048576
MAX_SOURCE_BYTES = 256 * 1024
MAX_CACHE_BYTES = 8 * 1048576
MAX_ATTEMPTS = 3
MAX_ROUNDS = 120000
CONDITION_SECONDS = 90.0
LEASE_SECONDS = 15.0
START_SECONDS = 12.0
CLEANUP_SECONDS = 5.0
WORKER_IDLE_SECONDS = 20.0
WORKER_WRITE_SECONDS = 5.0
EXECUTION_IDENTITY_SCOPE = "distinct reported execution namespaces; physical ownership UNKNOWN"
IDENTITY_KIND = "linux_execution_namespace_v1"
NAMESPACE_NAMES = ("cgroup", "ipc", "mnt", "net", "pid", "user", "uts")
MAX_IDENTITY_BYTES = 4096
MAX_CGROUP_BYTES = 16384
MAX_EVENTS = 50000
MAX_STDERR_BYTES = 65536
PRUNE_RULE = (
    "Reject any condition with incorrect/missing outputs, unbounded retries, or failed worker cleanup. "
    "Prefer H1 unless H2/H3 median verified tasks/second improves by at least 15% on at least two "
    "workloads and regresses by no more than 10% on the remaining workload. If neither qualifies, "
    "integrate correctness/measurement improvements only. No claim of 100x improvement without measured 100x evidence."
)
WORKLOADS = (
    {"id": "cpu", "tasks": 96, "payload_bytes": 2048, "rounds": 30000, "seed": 104729},
    {"id": "rpc", "tasks": 256, "payload_bytes": 512, "rounds": 1, "seed": 130363},
    {"id": "locality", "tasks": 128, "payload_bytes": 65536, "rounds": 512,
     "seed": 155921, "partitions": 8, "hot_partition_tasks": 96},
)
LIMITS = {
    "workers": WORKERS, "processes_per_node": 1, "chunk_size": CHUNK_SIZE,
    "max_tasks": MAX_TASKS, "max_inflight_tasks": MAX_INFLIGHT,
    "input_bytes_per_task": MAX_INPUT_BYTES, "frame_bytes": MAX_FRAME_BYTES,
    "cache_bytes_per_worker": MAX_CACHE_BYTES, "max_attempts": MAX_ATTEMPTS,
    "condition_seconds": CONDITION_SECONDS, "lease_seconds": LEASE_SECONDS,
    "startup_seconds": START_SECONDS, "cleanup_seconds": CLEANUP_SECONDS,
    "worker_idle_seconds": WORKER_IDLE_SECONDS,
    "worker_write_seconds": WORKER_WRITE_SECONDS,
}


class ProtocolError(Exception):
    pass


class WorkerInterrupted(Exception):
    pass


class ExperimentCancelled(Exception):
    pass


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), allow_nan=False).encode("utf-8")


def digest_bytes(data):
    return hashlib.sha256(data).hexdigest()


def object_hash(value):
    return digest_bytes(canonical(value))


def read_bounded(filename, maximum):
    with open(filename, "rb") as stream:
        data = stream.read(maximum + 1)
    if len(data) > maximum:
        raise ValueError("file exceeds declared size limit")
    return data


def source_bytes():
    return read_bounded(Path(__file__), MAX_SOURCE_BYTES)


def load_registration(filename):
    data = read_bounded(filename, 65536)
    if digest_bytes(data) != REGISTRATION_SHA256:
        raise ValueError("preregistration hash differs; re-review before any run")
    document = json.loads(data)
    expected_budget = {
        "initial_workers": 4, "max_processes_per_worker": 2,
        "max_inflight_tasks": 64, "timeout_seconds_per_condition": 90,
        "input_bytes_per_task_max": 1048576,
    }
    if (document.get("id") != "architecture-01" or document.get("replicates") != 3
            or document.get("prune_rule") != PRUNE_RULE
            or document.get("budget") != expected_budget
            or [row["id"] for row in document.get("conditions", [])] != list(CONDITIONS)
            or [row["id"] for row in document.get("workloads", [])] != ["cpu", "rpc", "locality"]):
        raise ValueError("unsupported preregistration")
    return document


def registry_targets(document, names):
    """Select two allowlisted fields; never return/log an entire registry row."""
    if len(names) != WORKERS or len(set(names)) != WORKERS:
        raise ValueError("exactly four distinct registered worker names are required")
    rows = document.get("studios", document) if isinstance(document, dict) else document
    if isinstance(rows, dict):
        entries = [(key, value) for key, value in rows.items() if isinstance(value, dict)]
    elif isinstance(rows, list):
        entries = [(None, value) for value in rows if isinstance(value, dict)]
    else:
        raise ValueError("unsupported registry structure")
    if len(entries) > 256:
        raise ValueError("registry exceeds bounded peer inventory")
    selected = {}
    for key, row in entries:
        name, host = row.get("name", key), row.get("ts_host")
        if name not in names:
            continue
        if name in selected or not isinstance(host, str):
            raise ValueError("duplicate or incomplete selected registry entry")
        if not isinstance(name, str) or not re.fullmatch(r"[A-Za-z0-9_.-]{1,80}", name):
            raise ValueError("invalid registered worker name")
        if host.endswith(SSH_SUFFIX):
            host = host[:-len(SSH_SUFFIX)]
        if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9-]{0,62}", host):
            raise ValueError("invalid registered ts_host")
        selected[name] = {"name": name, "host": host + SSH_SUFFIX}
    if set(selected) != set(names):
        raise ValueError("selected workers are not all registered")
    targets = [selected[name] for name in names]
    if len({row["host"] for row in targets}) != WORKERS:
        raise ValueError("selected names alias the same SSH target")
    return targets


def build_plan(transport, registration, targets=None, registry_document=None):
    if transport == "ssh":
        peers = registry_targets(registry_document, targets or [])
    elif transport == "local":
        peers = [{"name": "local-%d" % index, "host": None} for index in range(WORKERS)]
    else:
        raise ValueError("unsupported transport")
    plan = {
        "schema": 2, "registration_id": registration["id"],
        "registration_sha256": REGISTRATION_SHA256,
        "source_sha256": digest_bytes(source_bytes()), "transport": transport,
        "targets": peers, "limits": dict(LIMITS), "workloads": [dict(row) for row in WORKLOADS],
        "replicates": 3, "workload_order": ["cpu", "rpc", "locality"],
        "condition_orders": [["H1", "H2", "H3"], ["H2", "H3", "H1"], ["H3", "H1", "H2"]],
        "prune_rule": PRUNE_RULE,
        "identity_kind": IDENTITY_KIND, "physical_ownership": "UNKNOWN",
        "scope": ("four registered SSH execution namespaces; physical ownership UNKNOWN" if transport == "ssh"
                  else "four local subprocesses; execution namespace count is measured"),
    }
    return dict(plan, plan_sha256=object_hash(plan))


def validate_plan(plan, registration):
    content = {key: value for key, value in plan.items() if key != "plan_sha256"}
    if object_hash(content) != plan.get("plan_sha256"):
        raise ValueError("plan hash differs")
    targets = plan.get("targets", [])
    if len(targets) != WORKERS or len({row.get("name") for row in targets}) != WORKERS:
        raise ValueError("plan must pin four worker targets")
    if plan.get("transport") == "ssh":
        registry = {row["name"]: {"ts_host": row["host"]} for row in targets}
        expected = build_plan("ssh", registration, [row["name"] for row in targets], registry)
    else:
        expected = build_plan(plan.get("transport"), registration)
    if plan != expected:
        raise ValueError("source, fixed workloads, targets, or registered budgets changed")


def make_workload(definition):
    if (type(definition.get("tasks")) is not int or not 0 < definition["tasks"] <= MAX_TASKS
            or type(definition.get("payload_bytes")) is not int
            or not 0 <= definition["payload_bytes"] <= MAX_INPUT_BYTES
            or type(definition.get("rounds")) is not int or not 0 < definition["rounds"] <= MAX_ROUNDS):
        raise ValueError("workload exceeds declared bounds")
    inputs, tasks = {}, []
    for index in range(definition["tasks"]):
        partition = index
        if definition["id"] == "locality":
            partition = 0 if index < definition["hot_partition_tasks"] else 1 + (index - definition["hot_partition_tasks"]) % 7
        label = "%s:%d:%d" % (definition["id"], definition["seed"], partition)
        payload = hashlib.shake_256(label.encode("ascii")).digest(definition["payload_bytes"])
        key = digest_bytes(payload)
        inputs[key] = payload
        tasks.append({"id": "%s-%04d" % (definition["id"], index), "input": key,
                      "nonce": definition["seed"] + index, "rounds": definition["rounds"],
                      "partition": partition})
        validate_specification(tasks[-1])
    if not 0 < len(tasks) <= MAX_TASKS or sum(map(len, inputs.values())) > MAX_CACHE_BYTES:
        raise ValueError("workload exceeds fixed task/input bounds")
    return {"id": definition["id"], "tasks": tasks, "inputs": inputs,
            "taskset_sha256": object_hash(tasks),
            "inputs_sha256": object_hash({key: len(value) for key, value in inputs.items()})}


def oracle_outputs(workload):
    """Sequential oracle; deliberately does not call the worker task function."""
    results = {}
    for specification in workload["tasks"]:
        hasher = hashlib.sha256()
        hasher.update(workload["inputs"][specification["input"]])
        hasher.update(int(specification["nonce"]).to_bytes(8, "big"))
        value = hasher.digest()
        counter = 0
        while counter < specification["rounds"]:
            hasher = hashlib.sha256()
            hasher.update(value)
            hasher.update(counter.to_bytes(4, "big"))
            value = hasher.digest()
            counter += 1
        results[specification["id"]] = value.hex()
    return results


def task_digest(payload, nonce, rounds, cancelled=lambda: False):
    value = hashlib.sha256(payload + nonce.to_bytes(8, "big")).digest()
    for index in range(rounds):
        if index % 128 == 0 and cancelled():
            raise ExperimentCancelled()
        value = hashlib.sha256(value + index.to_bytes(4, "big")).digest()
    return value.hex()


def validate_specification(task):
    if not isinstance(task, dict) or set(task) != {"id", "input", "nonce", "rounds", "partition"}:
        raise ProtocolError("invalid task fields")
    if not isinstance(task["id"], str) or not re.fullmatch(r"[A-Za-z0-9_-]{1,80}", task["id"]):
        raise ProtocolError("invalid task ID")
    if not isinstance(task["input"], str) or not re.fullmatch(r"[0-9a-f]{64}", task["input"]):
        raise ProtocolError("invalid input digest")
    for field, maximum in (("nonce", 2 ** 63 - 1), ("rounds", MAX_ROUNDS), ("partition", MAX_TASKS)):
        if type(task[field]) is not int or not 0 <= task[field] <= maximum:
            raise ProtocolError("invalid integer task field")
    if task["rounds"] == 0:
        raise ProtocolError("zero rounds are unsupported")


def decode_payload(encoded, expected):
    if not isinstance(encoded, str) or len(encoded) > 4 * ((MAX_INPUT_BYTES + 2) // 3):
        raise ProtocolError("oversized encoded payload")
    try:
        data = base64.b64decode(encoded, validate=True)
    except (ValueError, TypeError):
        raise ProtocolError("invalid payload encoding") from None
    if len(data) > MAX_INPUT_BYTES or digest_bytes(data) != expected:
        raise ProtocolError("oversized or mismatched input payload")
    return data


def identity_hash(value):
    return isinstance(value, str) and re.fullmatch(r"[0-9a-f]{64}", value) is not None


def identity_unavailable(identity):
    missing = [name for name in ("machine_id", "boot_id", "cgroup")
               if identity[name + "_sha256"] is None]
    return missing + ["namespace:" + name for name in NAMESPACE_NAMES if identity["namespaces"][name] is None]


def namespace_key(identity):
    """A namespace tuple within a reported boot; endpoint, hostname and PID cannot split aliases."""
    if identity["boot_id_sha256"] is None or any(value is None for value in identity["namespaces"].values()):
        return None
    return object_hash({"kind": IDENTITY_KIND, "boot_id_sha256": identity["boot_id_sha256"],
                        "namespaces": identity["namespaces"]})


def validate_execution_identity(identity, require_complete=False):
    """Validate a bounded observation, including derived hashes, rather than trusting an ID label."""
    fields = {"schema", "kind", "hostname", "hostname_sha256", "machine_id_sha256", "boot_id_sha256",
              "cgroup_sha256", "namespaces", "unavailable", "execution_namespace_id", "fingerprint_sha256",
              "physical_ownership"}
    if (not isinstance(identity, dict) or set(identity) != fields
            or len(canonical(identity)) > MAX_IDENTITY_BYTES
            or type(identity["schema"]) is not int or identity["schema"] != 1
            or identity["kind"] != IDENTITY_KIND or identity["physical_ownership"] != "UNKNOWN"
            or not isinstance(identity["hostname"], str)
            or not re.fullmatch(r"[A-Za-z0-9_.-]{1,253}", identity["hostname"])
            or identity["hostname_sha256"] != digest_bytes(identity["hostname"].encode("ascii"))
            or any(value is not None and not identity_hash(value) for value in
                   (identity["machine_id_sha256"], identity["boot_id_sha256"], identity["cgroup_sha256"]))
            or not isinstance(identity["namespaces"], dict) or set(identity["namespaces"]) != set(NAMESPACE_NAMES)):
        raise ProtocolError("invalid execution identity fields")
    for value in identity["namespaces"].values():
        if value is not None and (not isinstance(value, dict) or set(value) != {"device", "inode"}
                or type(value["device"]) is not int or not 0 <= value["device"] < 2 ** 64
                or type(value["inode"]) is not int or not 0 < value["inode"] < 2 ** 64):
            raise ProtocolError("invalid namespace device or inode")
    if (identity["unavailable"] != identity_unavailable(identity)
            or identity["execution_namespace_id"] != namespace_key(identity)
            or identity["fingerprint_sha256"] != object_hash({key: value for key, value in identity.items()
                                                             if key != "fingerprint_sha256"})
            or (require_complete and identity["unavailable"])):
        raise ProtocolError("incomplete or inconsistent execution identity")


def execution_identity(hostname, machine_id_sha256, boot_id_sha256, cgroup_sha256, namespaces):
    identity = {"schema": 1, "kind": IDENTITY_KIND, "hostname": hostname,
                "hostname_sha256": digest_bytes(hostname.encode("utf-8")),
                "machine_id_sha256": machine_id_sha256, "boot_id_sha256": boot_id_sha256,
                "cgroup_sha256": cgroup_sha256, "namespaces": namespaces, "physical_ownership": "UNKNOWN"}
    identity["unavailable"] = identity_unavailable(identity)
    identity["execution_namespace_id"] = namespace_key(identity)
    identity["fingerprint_sha256"] = object_hash(identity)
    validate_execution_identity(identity)
    return identity


def measured_execution_identity():
    fingerprints = {}
    for name, filename, pattern in (
            ("machine_id", "/etc/machine-id", rb"[0-9a-fA-F]{32}"),
            ("boot_id", "/proc/sys/kernel/random/boot_id",
             rb"[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}")):
        fingerprints[name] = None
        try:
            value = read_bounded(filename, 256).strip().lower()
            if re.fullmatch(pattern, value):
                fingerprints[name] = digest_bytes(value)
        except (OSError, ValueError):
            pass
    cgroup_sha256 = None
    try:
        membership = read_bounded("/proc/self/cgroup", MAX_CGROUP_BYTES).decode("ascii").splitlines()
        if (not 0 < len(membership) <= 64
                or any(not re.fullmatch(r"[0-9]{1,10}:[A-Za-z0-9_=,.-]*:/[^\x00-\x1f]*", row)
                       for row in membership)):
            raise ValueError("invalid cgroup membership")
        cgroup_sha256 = object_hash(sorted(membership))
    except (OSError, ValueError, UnicodeError):
        pass
    namespaces = {}
    for name in NAMESPACE_NAMES:
        namespaces[name] = None
        try:
            measured = os.stat("/proc/self/ns/" + name)
            namespaces[name] = {"device": measured.st_dev, "inode": measured.st_ino}
        except OSError:
            pass
    return execution_identity(socket.gethostname(), fingerprints["machine_id"], fingerprints["boot_id"],
                              cgroup_sha256, namespaces)


def validate_namespace_peers(identities, controller):
    """Reject endpoint aliases using namespace keys, even if other fingerprints differ."""
    if len(identities) != WORKERS:
        raise ProtocolError("four execution namespace observations are required")
    for identity in identities + [controller]:
        validate_execution_identity(identity, require_complete=True)
    keys = {identity["execution_namespace_id"] for identity in identities}
    if len(keys) != WORKERS or controller["execution_namespace_id"] in keys:
        raise ProtocolError("SSH run requires four distinct execution namespaces excluding the controller")


def host_identity():
    quota = {"measured": False, "quota_cpus": None, "mode": "unavailable"}
    try:
        parts = read_bounded("/sys/fs/cgroup/cpu.max", 256).decode("ascii").split()
        if len(parts) == 2 and int(parts[1]) > 0:
            quota = {"measured": True, "quota_cpus": None if parts[0] == "max" else int(parts[0]) / int(parts[1]),
                     "mode": "unlimited" if parts[0] == "max" else "cgroup_v2"}
    except (OSError, ValueError, UnicodeError):
        pass
    if not quota["measured"]:
        try:
            quota_value = int(read_bounded("/sys/fs/cgroup/cpu/cpu.cfs_quota_us", 256))
            period = int(read_bounded("/sys/fs/cgroup/cpu/cpu.cfs_period_us", 256))
            if period > 0:
                quota = {"measured": True, "quota_cpus": None if quota_value < 0 else quota_value / period,
                         "mode": "unlimited" if quota_value < 0 else "cgroup_v1"}
        except (OSError, ValueError):
            pass
    affinity = len(os.sched_getaffinity(0)) if hasattr(os, "sched_getaffinity") else None
    return {"execution": measured_execution_identity(),
            "pid": os.getpid(), "python": list(sys.version_info[:3]), "cpu_quota": quota,
            "affinity_cpus": affinity}


def validate_worker_identity(identity, transport):
    if (not isinstance(identity, dict)
            or set(identity) != {"execution", "pid", "python", "cpu_quota", "affinity_cpus"}
            or type(identity["pid"]) is not int or not 0 < identity["pid"] < 2 ** 32
            or not isinstance(identity["python"], list) or len(identity["python"]) != 3
            or any(type(value) is not int or not 0 <= value <= 65535 for value in identity["python"])
            or (identity["affinity_cpus"] is not None and (type(identity["affinity_cpus"]) is not int
                    or not 0 < identity["affinity_cpus"] <= 1048576))):
        raise ProtocolError("invalid worker identity metadata")
    validate_execution_identity(identity["execution"], require_complete=transport == "ssh")
    quota = identity["cpu_quota"]
    if (not isinstance(quota, dict) or set(quota) != {"measured", "quota_cpus", "mode"}
            or type(quota["measured"]) is not bool
            or (not quota["measured"] and quota != {"measured": False, "quota_cpus": None, "mode": "unavailable"})
            or (quota["measured"] and (quota["mode"] not in ("unlimited", "cgroup_v1", "cgroup_v2")
                or (quota["mode"] == "unlimited" and quota["quota_cpus"] is not None)
                or (quota["mode"] != "unlimited" and (type(quota["quota_cpus"]) not in (int, float)
                    or not math.isfinite(quota["quota_cpus"]) or quota["quota_cpus"] <= 0))))
            or (transport == "ssh" and quota["measured"] is not True)):
        raise ProtocolError("worker lacks typed measured quota")


class WorkerState:
    def __init__(self):
        self.inputs = collections.OrderedDict()
        self.cache_bytes = 0
        self.results = collections.OrderedDict()

    def prepare(self, message):
        if message.get("op") != "execute" or message.get("mode") not in CONDITIONS:
            raise ProtocolError("unsupported operation or condition")
        tasks = message.get("tasks")
        maximum = 1 if message["mode"] == "H1" else CHUNK_SIZE
        if not isinstance(tasks, list) or not 0 < len(tasks) <= maximum:
            raise ProtocolError("invalid chunk size")
        task_ids = set()
        for row in tasks:
            if not isinstance(row, dict):
                raise ProtocolError("invalid task")
            validate_specification({key: value for key, value in row.items() if key != "payload"})
            if row["id"] in task_ids:
                raise ProtocolError("duplicate task in chunk")
            task_ids.add(row["id"])
        prepared = []
        supplied = message.get("inputs", {})
        if not isinstance(supplied, dict) or len(supplied) > CHUNK_SIZE:
            raise ProtocolError("invalid input cache update")
        for key, encoded in supplied.items():
            if not isinstance(key, str) or not re.fullmatch(r"[0-9a-f]{64}", key):
                raise ProtocolError("invalid cache key")
            data = decode_payload(encoded, key)
            if key in self.inputs:
                self.cache_bytes -= len(self.inputs.pop(key))
            self.inputs[key] = data
            self.cache_bytes += len(data)
            while self.cache_bytes > MAX_CACHE_BYTES:
                _, evicted = self.inputs.popitem(last=False)
                self.cache_bytes -= len(evicted)
        for row in tasks:
            if not isinstance(row, dict):
                raise ProtocolError("invalid task")
            task = {key: value for key, value in row.items() if key != "payload"}
            validate_specification(task)
            if message["mode"] == "H3":
                if "payload" in row or task["input"] not in self.inputs:
                    raise ProtocolError("missing cached input")
                payload = self.inputs[task["input"]]
                self.inputs.move_to_end(task["input"])
            else:
                if supplied or "payload" not in row:
                    raise ProtocolError("central RPC requires explicit task payloads")
                payload = decode_payload(row["payload"], task["input"])
            fingerprint = object_hash(task)
            cached = self.results.get(task["id"])
            if cached is not None and cached[0] != fingerprint:
                raise ProtocolError("task ID reused with a different specification")
            prepared.append((task, payload, fingerprint))
        return prepared

    def execute(self, message, emit, cancelled):
        prepared = self.prepare(message)
        fault = message.get("fault")
        if fault not in (None, "interrupt_once", "interrupt_always", "duplicate_results"):
            raise ProtocolError("unsupported stress fault")
        for index, (task, payload, fingerprint) in enumerate(prepared):
            if cancelled():
                raise ExperimentCancelled()
            before = time.process_time_ns()
            cached = self.results.get(task["id"])
            output = cached[1] if cached is not None else task_digest(payload, task["nonce"], task["rounds"], cancelled)
            cpu_ns = time.process_time_ns() - before
            self.results[task["id"]] = (fingerprint, output)
            while len(self.results) > MAX_TASKS:
                self.results.popitem(last=False)
            result = {"kind": "task_result", "lease": message["lease"], "task_id": task["id"],
                      "digest": output, "executed": cached is None, "cpu_ns": cpu_ns,
                      "rounds": task["rounds"] if cached is None else 0}
            emit(result)
            if fault == "duplicate_results" and index == 0:
                emit(dict(result, executed=False, cpu_ns=0, rounds=0))
            if fault in ("interrupt_once", "interrupt_always") and index == min(1, len(prepared) - 1):
                os._exit(75)
        emit({"kind": "chunk_done", "lease": message["lease"],
              "task_ids": [task["id"] for task, _, _ in prepared], "cache_keys": list(self.inputs)})


def write_worker_frame(output_fd, data, stop, timeout):
    """Write a frame without letting a non-reading consumer strand the worker."""
    os.set_blocking(output_fd, False)
    deadline = time.monotonic() + timeout
    while data:
        if time.monotonic() >= deadline:
            raise TimeoutError("worker output deadline exceeded")
        try:
            written = os.write(output_fd, data)
        except BlockingIOError:
            if stop.is_set():
                raise BrokenPipeError("worker output cancelled under backpressure")
            stop.wait(min(0.01, max(0.0, deadline - time.monotonic())))
            continue
        if written <= 0:
            raise BrokenPipeError("worker output closed")
        data = data[written:]


def worker_main(source_sha256, run_id, worker_id):
    stop = threading.Event()
    incoming = queue.Queue(maxsize=2)
    last_input = [time.monotonic()]
    reader_error = []

    def emit(message):
        message = dict(message, run_id=run_id, worker_id=worker_id)
        data = canonical(message) + b"\n"
        if len(data) > MAX_FRAME_BYTES:
            stop.set()
            raise ProtocolError("worker output frame exceeds limit")
        write_worker_frame(sys.stdout.fileno(), data, stop, WORKER_WRITE_SECONDS)

    def read_messages():
        buffer = bytearray()
        try:
            while not stop.is_set():
                chunk = os.read(sys.stdin.fileno(), 65536)
                if not chunk:
                    stop.set()
                    return
                buffer.extend(chunk)
                if len(buffer) > MAX_FRAME_BYTES:
                    raise ProtocolError("controller input frame exceeds limit")
                while b"\n" in buffer:
                    line, _, remaining = buffer.partition(b"\n")
                    buffer = bytearray(remaining)
                    message = json.loads(line)
                    if not isinstance(message, dict) or message.get("run_id") != run_id:
                        raise ProtocolError("wrong run identity")
                    last_input[0] = time.monotonic()
                    if message.get("op") in ("cancel", "shutdown"):
                        stop.set()
                        return
                    while not stop.is_set():
                        try:
                            incoming.put(message, timeout=0.1)
                            break
                        except queue.Full:
                            continue
        except (OSError, ValueError, ProtocolError):
            reader_error.append("invalid_or_closed_input")
            stop.set()

    def cancelled():
        return stop.is_set() or time.monotonic() - last_input[0] > WORKER_IDLE_SECONDS

    reader = threading.Thread(target=read_messages, daemon=True)
    reader.start()
    try:
        emit({"kind": "hello", "source_sha256": source_sha256, "identity": host_identity()})
        state = WorkerState()
        while not cancelled():
            try:
                message = incoming.get(timeout=0.1)
            except queue.Empty:
                continue
            try:
                if not isinstance(message.get("lease"), str) or not re.fullmatch(r"[A-Za-z0-9:_-]{1,160}", message["lease"]):
                    raise ProtocolError("invalid lease identity")
                state.execute(message, emit, cancelled)
            except ProtocolError:
                emit({"kind": "request_error", "lease": message.get("lease"), "code": "invalid_request"})
            except ExperimentCancelled:
                emit({"kind": "chunk_cancelled", "lease": message.get("lease")})
                break
        emit({"kind": "bye", "reader_error": reader_error, "reason": "cancel_eof_shutdown_or_idle_expiry"})
    except TimeoutError:
        os._exit(76)
    except (BrokenPipeError, OSError):
        pass
    finally:
        stop.set()


# One bounded source line is consumed before RPC begins. __name__ prevents the
# controller CLI from running in the remote interpreter. No remote file install.
BOOTSTRAP = (
    "import sys,json,hashlib;"
    "b=sys.stdin.buffer.readline(262145);"
    "h=json.loads(b);s=h['source'].encode('utf-8');"
    "assert len(b)<=262144 and len(s)<=262144;"
    "assert hashlib.sha256(s).hexdigest()==h['source_sha256'];"
    "n={'__name__':'architecture_worker','__file__':'<stdin-source>'};"
    "exec(compile(s,'<stdin-source>','exec'),n);"
    "n['worker_main'](h['source_sha256'],h['run_id'],h['worker_id'])"
)


def worker_argv(transport, target):
    if transport == "local":
        return [sys.executable, "-u", "-c", BOOTSTRAP]
    if transport != "ssh" or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9-]{0,62}\.tail42abc9\.ts\.net", target["host"]):
        raise ValueError("unregistered SSH destination")
    return ["ssh", "-T", "-p", str(SSH_PORT), "-l", SSH_USER,
            "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
            "-o", "ConnectTimeout=8", "-o", "ServerAliveInterval=3",
            "-o", "ServerAliveCountMax=2", "--", target["host"],
            "exec python3 -u -c " + shlex.quote(BOOTSTRAP)]


class Events:
    def __init__(self, stream):
        self.stream = stream
        self.count = 0

    def emit(self, event_name, **fields):
        self.count += 1
        if self.count > MAX_EVENTS:
            raise ProtocolError("event budget exhausted")
        record = dict(fields, event=event_name, monotonic_ns=time.monotonic_ns(), wall_time_ns=time.time_ns())
        encoded = canonical(record)
        if len(encoded) > 65536:
            raise ProtocolError("event exceeds limit")
        self.stream.write(encoded.decode("utf-8") + "\n")
        self.stream.flush()


class PeerRPC:
    def __init__(self, transport, target, slot, source, run_id, events):
        self.transport, self.target, self.slot = transport, target, slot
        self.source, self.run_id, self.events = source, run_id, events
        self.process = None
        self.hello = None
        self.known_inputs = set()
        self.sent = self.received = self.payload_bytes = 0
        self.stderr_bytes = 0
        self.stderr_hash = hashlib.sha256()
        self.stderr_overflow = False
        self.stderr_task = None
        self.bye_seen = False
        self.cleanup_record = None

    def event(self, event_name, **fields):
        # Every worker-scoped row identifies the exact pinned target.
        self.events.emit(event_name, run_id=self.run_id, worker_id=self.slot, target=self.target["name"], **fields)

    async def send(self, message, payload_bytes=0):
        data = canonical(message) + b"\n"
        if len(data) > MAX_FRAME_BYTES:
            raise ProtocolError("controller output frame exceeds limit")
        self.process.stdin.write(data)
        self.sent += len(data)
        self.payload_bytes += payload_bytes
        await asyncio.wait_for(self.process.stdin.drain(), LEASE_SECONDS)
        self.event("rpc_tx", message_kind=message.get("op", "bootstrap"), bytes=len(data))

    async def receive(self, timeout, cancel=None):
        if cancel is not None and cancel.is_set():
            raise ExperimentCancelled()
        if timeout <= 0:
            raise asyncio.TimeoutError()
        read = asyncio.create_task(self.process.stdout.readline())
        cancellation = asyncio.create_task(cancel.wait()) if cancel is not None else None
        pending = [read] + ([cancellation] if cancellation else [])
        try:
            done, _ = await asyncio.wait(pending, timeout=max(0.001, timeout), return_when=asyncio.FIRST_COMPLETED)
            if read in done:
                data = read.result()
                self.received += len(data)
            if cancellation is not None and cancellation in done and cancel.is_set():
                raise ExperimentCancelled()
            if read not in done:
                raise asyncio.TimeoutError()
        finally:
            for operation in pending:
                if not operation.done():
                    operation.cancel()
            await asyncio.gather(*pending, return_exceptions=True)
        if not data:
            try:
                code = await asyncio.wait_for(self.process.wait(), 1.0)
            except asyncio.TimeoutError:
                raise ProtocolError("EOF without observed child exit") from None
            if code == 75:
                raise WorkerInterrupted()
            raise ProtocolError("worker RPC closed")
        if len(data) > MAX_FRAME_BYTES or not data.endswith(b"\n"):
            raise ProtocolError("invalid worker frame")
        try:
            message = json.loads(data)
        except (ValueError, UnicodeError):
            raise ProtocolError("invalid worker JSON") from None
        if (not isinstance(message, dict) or message.get("run_id") != self.run_id
                or message.get("worker_id") != self.slot):
            raise ProtocolError("worker run identity mismatch")
        self.event("rpc_rx", message_kind=message.get("kind"), bytes=len(data))
        if message.get("kind") == "bye":
            self.bye_seen = True
        return message

    async def drain_stderr(self):
        while True:
            data = await self.process.stderr.read(4096)
            if not data:
                return
            self.stderr_bytes += len(data)
            self.stderr_hash.update(data)
            if self.stderr_bytes > MAX_STDERR_BYTES:
                self.stderr_overflow = True
                if self.process.returncode is None:
                    try:
                        self.process.kill()
                    except ProcessLookupError:
                        pass

    async def start(self):
        bootstrap = {"source": self.source.decode("utf-8"), "source_sha256": digest_bytes(self.source),
                     "run_id": self.run_id, "worker_id": self.slot}
        if len(canonical(bootstrap)) + 1 > MAX_SOURCE_BYTES:
            raise ProtocolError("bootstrap frame exceeds limit")
        self.process = await asyncio.create_subprocess_exec(
            *worker_argv(self.transport, self.target), stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.PIPE,
            limit=MAX_FRAME_BYTES + 1)
        self.stderr_task = asyncio.create_task(self.drain_stderr())
        await self.send(bootstrap)
        hello = await self.receive(START_SECONDS)
        if hello.get("kind") != "hello" or hello.get("source_sha256") != digest_bytes(self.source):
            raise ProtocolError("worker source identity mismatch")
        identity = hello.get("identity", {})
        validate_worker_identity(identity, self.transport)
        self.hello = identity
        self.event("worker_hello", identity=identity, source_sha256=hello["source_sha256"], child_pid=self.process.pid)

    async def chunk(self, condition, tasks, inputs, lease, cancelled, observe, fault=None):
        rows, supplied = [], {}
        payload_bytes = 0
        for task in tasks:
            row = dict(task)
            data = inputs[task["input"]]
            if condition == "H3":
                if task["input"] not in self.known_inputs and task["input"] not in supplied:
                    supplied[task["input"]] = base64.b64encode(data).decode("ascii")
                    payload_bytes += len(data)
            else:
                row["payload"] = base64.b64encode(data).decode("ascii")
                payload_bytes += len(data)
            rows.append(row)
        await self.send({"op": "execute", "mode": condition, "tasks": rows, "inputs": supplied,
                         "lease": lease, "run_id": self.run_id, "fault": fault}, payload_bytes)
        deadline = time.monotonic() + LEASE_SECONDS
        ids, seen = {task["id"] for task in tasks}, set()
        while True:
            response = await self.receive(deadline - time.monotonic(), cancelled)
            if response.get("lease") != lease:
                self.event("stale_confirmation_rejected", expected_lease=lease, observed_lease=response.get("lease"))
                raise ProtocolError("stale lease confirmation")
            if response.get("kind") == "task_result":
                if response.get("task_id") not in ids:
                    raise ProtocolError("result outside leased task set")
                observe(response, self)
                seen.add(response["task_id"])
            elif response.get("kind") == "chunk_done":
                completed = response.get("task_ids")
                if (not isinstance(completed, list) or any(not isinstance(key, str) for key in completed)
                        or len(completed) != len(ids) or set(completed) != ids or seen != ids):
                    raise ProtocolError("incomplete chunk confirmation")
                keys = response.get("cache_keys", [])
                if (not isinstance(keys, list) or len(keys) > MAX_TASKS
                        or any(not isinstance(key, str) or not re.fullmatch(r"[0-9a-f]{64}", key) for key in keys)):
                    raise ProtocolError("invalid cache receipt")
                self.known_inputs = set(keys)
                return
            else:
                raise ProtocolError("worker rejected or cancelled chunk")

    async def close(self, cancel=False):
        if self.cleanup_record is not None:
            return self.cleanup_record
        before = time.monotonic()
        terminated = killed = False
        if self.process is None:
            record = {"confirmed": True, "started": False, "exit_code": None}
        else:
            deadline = before + CLEANUP_SECONDS
            if self.process.returncode is None:
                try:
                    await asyncio.wait_for(self.send({"op": "cancel" if cancel else "shutdown", "run_id": self.run_id}), 0.5)
                except (OSError, ValueError, ProtocolError, WorkerInterrupted, asyncio.TimeoutError):
                    pass
            try:
                while not self.bye_seen and self.process.returncode in (None, 0) and time.monotonic() < deadline - 1.0:
                    await self.receive(deadline - 1.0 - time.monotonic())
            except (OSError, ValueError, ProtocolError, WorkerInterrupted, asyncio.TimeoutError):
                pass
            self.process.stdin.close()
            try:
                await asyncio.wait_for(self.process.wait(), max(0.05, deadline - time.monotonic() - 0.75))
            except asyncio.TimeoutError:
                terminated = True
                try:
                    self.process.terminate()
                except ProcessLookupError:
                    pass
                try:
                    await asyncio.wait_for(self.process.wait(), 0.25)
                except asyncio.TimeoutError:
                    killed = True
                    try:
                        self.process.kill()
                    except ProcessLookupError:
                        pass
                    try:
                        await asyncio.wait_for(self.process.wait(), 0.25)
                    except asyncio.TimeoutError:
                        pass
            if self.stderr_task is not None:
                try:
                    await asyncio.wait_for(self.stderr_task, 0.1)
                except asyncio.TimeoutError:
                    self.stderr_task.cancel()
                    await asyncio.gather(self.stderr_task, return_exceptions=True)
            code = self.process.returncode
            observed_exit = code is not None
            remote_exit = observed_exit and ((code == 0 and self.bye_seen) or code == 75)
            record = {
                "started": True, "exit_code": code, "bye_seen": self.bye_seen,
                "local_child_exited": observed_exit,
                "remote_exit_confirmed": remote_exit if self.transport == "ssh" else None,
                "confirmed": observed_exit and not self.stderr_overflow and (self.transport == "local" or remote_exit),
                "terminate_sent": terminated, "kill_sent": killed,
            }
        record.update({"seconds": time.monotonic() - before, "stdin_bytes_queued": self.sent,
                       "stdout_bytes_read": self.received, "input_payload_bytes": self.payload_bytes,
                       "stderr_bytes": self.stderr_bytes, "stderr_sha256": self.stderr_hash.hexdigest(),
                        "stderr_overflow": self.stderr_overflow, "worker_slot": self.slot,
                        "child_pid": self.process.pid if self.process is not None else None,
                        "execution_namespace_id": self.hello["execution"]["execution_namespace_id"] if self.hello else None,
                        "machine_id_sha256": self.hello["execution"]["machine_id_sha256"] if self.hello else None,
                        "identity_fingerprint_sha256": self.hello["execution"]["fingerprint_sha256"] if self.hello else None})
        self.cleanup_record = record
        self.event("worker_cleanup", **record)
        return record


class ChunkQueues:
    def __init__(self, condition, workload):
        self.condition = condition
        self.queues = [collections.deque() for _ in range(WORKERS)]
        self.central = collections.deque()
        size = 1 if condition == "H1" else CHUNK_SIZE
        tasks = workload["tasks"]
        if condition != "H3":
            self.central.extend(tasks[start:start + size] for start in range(0, len(tasks), size))
        else:
            buckets = [[] for _ in range(WORKERS)]
            for index, task in enumerate(tasks):
                owner = task["partition"] % WORKERS if workload["id"] == "locality" else index % WORKERS
                buckets[owner].append(task)
            for owner, bucket in enumerate(buckets):
                if workload["id"] == "locality":
                    bucket.sort(key=lambda task: (task["partition"], task["id"]))
                self.queues[owner].extend(bucket[start:start + size] for start in range(0, len(bucket), size))

    def take(self, slot, known):
        if self.condition != "H3":
            return (self.central.popleft(), None) if self.central else (None, None)
        if self.queues[slot]:
            return self.queues[slot].popleft(), None
        candidates = []
        for owner, chunks in enumerate(self.queues):
            if chunks:
                chunk = chunks[-1]
                missing = len({task["input"] for task in chunk} - known)
                candidates.append((missing, -len(chunks), owner))
        if not candidates:
            return None, None
        _, _, victim = min(candidates)
        return self.queues[victim].pop(), victim


async def run_condition(plan, condition, workload, oracle, events, replicate=0,
                        expected_hosts=None, fault=None, external_cancel=None, sample_index=None):
    if condition not in CONDITIONS or set(oracle) != {task["id"] for task in workload["tasks"]}:
        raise ValueError("invalid condition or oracle task scope")
    source = source_bytes()
    if digest_bytes(source) != plan["source_sha256"]:
        raise ValueError("source changed since plan creation")
    run_id = uuid.uuid4().hex
    started = time.monotonic()
    deadline = started + CONDITION_SECONDS - CLEANUP_SECONDS
    cancelled = asyncio.Event()
    peers, history, cleanups = [None] * WORKERS, [], []
    queues = ChunkQueues(condition, workload)
    accepted, mismatches, errors = {}, [], []
    per_worker = {str(slot): {"accepted": 0, "result_messages": 0, "executed": 0, "cpu_ns": 0, "sha_rounds": 0} for slot in range(WORKERS)}
    retries = duplicates = inflight = peak_inflight = 0
    lease_count = 0
    attempts_observed = []
    cancellation_observed = False
    hosts = expected_hosts if expected_hosts is not None else {}
    task_specs = {task["id"]: task for task in workload["tasks"]}
    events.emit("condition_start", run_id=run_id, condition=condition, workload=workload["id"],
                replicate=replicate, sample_index=sample_index, plan_sha256=plan["plan_sha256"],
                registration_sha256=REGISTRATION_SHA256, taskset_sha256=workload["taskset_sha256"],
                inputs_sha256=workload["inputs_sha256"], source_sha256=digest_bytes(source),
                oracle_output_sha256=object_hash(oracle), transport=plan["transport"], fault=fault)

    async def start_peer(slot):
        peer = PeerRPC(plan["transport"], plan["targets"][slot], slot, source, run_id, events)
        peers[slot] = peer
        history.append(peer)
        await peer.start()
        identity = peer.hello["execution"]
        target_name = plan["targets"][slot]["name"]
        if target_name in hosts and hosts[target_name] != identity:
            raise ProtocolError("pinned target changed execution identity observations")
        hosts[target_name] = identity
        return peer

    def observe(response, peer):
        nonlocal duplicates
        task_id, result = response["task_id"], response.get("digest")
        expected = oracle.get(task_id)
        correct = isinstance(result, str) and result == expected
        stats = per_worker[str(peer.slot)]
        stats["result_messages"] += 1
        if (type(response.get("cpu_ns")) is not int or response["cpu_ns"] < 0
                or type(response.get("executed")) is not bool or type(response.get("rounds")) is not int
                or response["rounds"] != (task_specs[task_id]["rounds"] if response["executed"] else 0)):
            raise ProtocolError("invalid worker work counters")
        stats["cpu_ns"] += response["cpu_ns"]
        stats["executed"] += int(response.get("executed") is True)
        stats["sha_rounds"] += response["rounds"]
        duplicate = task_id in accepted
        peer.event("task_observed", execution_namespace_id=peer.hello["execution"]["execution_namespace_id"],
                   machine_id_sha256=peer.hello["execution"]["machine_id_sha256"],
                   task_id=task_id, lease=response.get("lease"), digest=result,
                   oracle_digest=expected, oracle_matches=correct, duplicate_suppressed=duplicate,
                   executed=response["executed"], worker_cpu_ns=response["cpu_ns"], sha_rounds=response["rounds"])
        if not correct:
            mismatches.append(task_id)
            raise ProtocolError("independent oracle mismatch")
        if duplicate:
            duplicates += 1
        else:
            accepted[task_id] = result
            stats["accepted"] += 1
        if fault == "cancel_after_result":
            cancelled.set()

    async def actor(slot):
        nonlocal retries, inflight, peak_inflight, lease_count, cancellation_observed
        interrupted_once = False
        while not cancelled.is_set():
            peer = peers[slot]
            chunk, victim = queues.take(slot, peer.known_inputs)
            if chunk is None:
                return
            if victim is not None:
                missing_bytes = sum(len(workload["inputs"][key]) for key in {task["input"] for task in chunk} - peer.known_inputs)
                events.emit("queued_chunk_stolen", run_id=run_id, thief=slot, victim=victim,
                            task_ids=[task["id"] for task in chunk], missing_input_bytes=missing_bytes,
                            mechanism="central_mediated_unleased_queue_steal")
            inflight += len(chunk)
            peak_inflight = max(peak_inflight, inflight)
            if inflight > MAX_INFLIGHT:
                raise ProtocolError("in-flight task bound exceeded")
            try:
                for attempt in range(1, MAX_ATTEMPTS + 1):
                    if cancelled.is_set():
                        raise ExperimentCancelled()
                    if time.monotonic() >= deadline:
                        raise asyncio.TimeoutError()
                    attempts_observed.append(attempt)
                    lease_count += 1
                    lease = "%s:%d:%d:%d" % (run_id, slot, lease_count, attempt)
                    inject = None
                    if slot == 0 and fault in ("interrupt_once", "interrupt_always", "duplicate_results"):
                        if fault == "interrupt_always" or not interrupted_once:
                            inject = fault
                            interrupted_once = True
                    peer.event("lease_granted", lease=lease, attempt=attempt,
                               task_ids=[task["id"] for task in chunk], inflight_tasks=inflight)
                    try:
                        await peer.chunk(condition, chunk, workload["inputs"], lease, cancelled, observe, inject)
                        break
                    except WorkerInterrupted:
                        peer.event("worker_interrupted", lease=lease, attempt=attempt)
                        cleanup = await peer.close(cancel=True)
                        cleanups.append(cleanup)
                        if not cleanup["confirmed"] or attempt == MAX_ATTEMPTS:
                            raise ProtocolError("retry exhausted or old worker cleanup unconfirmed")
                        retries += 1
                        peer = await start_peer(slot)
                    except asyncio.TimeoutError:
                        cleanup = await peer.close(cancel=True)
                        cleanups.append(cleanup)
                        if not cleanup["confirmed"] or attempt == MAX_ATTEMPTS:
                            raise ProtocolError("lease expired with exhausted retry or uncertain cleanup")
                        retries += 1
                        peer = await start_peer(slot)
            finally:
                inflight -= len(chunk)

    async def watch_external():
        if external_cancel is not None:
            await external_cancel.wait()
            cancelled.set()

    watcher = asyncio.create_task(watch_external())
    actors, starts = [], []
    try:
        if external_cancel is not None and external_cancel.is_set():
            raise ExperimentCancelled()
        starts = [asyncio.create_task(start_peer(slot)) for slot in range(WORKERS)]
        await asyncio.wait_for(asyncio.gather(*starts), START_SECONDS)
        if cancelled.is_set():
            raise ExperimentCancelled()
        if plan["transport"] == "ssh":
            validate_namespace_peers([peer.hello["execution"] for peer in peers], host_identity()["execution"])
        actors = [asyncio.create_task(actor(slot)) for slot in range(WORKERS)]
        await asyncio.wait_for(asyncio.gather(*actors), max(0.01, deadline - time.monotonic()))
    except ExperimentCancelled:
        cancellation_observed = True
        cancelled.set()
    except (OSError, ValueError, ProtocolError, asyncio.TimeoutError) as error:
        errors.append(type(error).__name__)
        cancelled.set()
        events.emit("condition_error", run_id=run_id, error_type=type(error).__name__)
    finally:
        for operation in starts + actors:
            if not operation.done():
                operation.cancel()
        await asyncio.gather(*(starts + actors), return_exceptions=True)
        watcher.cancel()
        await asyncio.gather(watcher, return_exceptions=True)
        remaining = [peer for peer in history if peer.cleanup_record is None]
        outcomes = await asyncio.gather(*(peer.close(cancel=cancelled.is_set()) for peer in remaining), return_exceptions=True)
        for peer, outcome in zip(remaining, outcomes):
            if isinstance(outcome, BaseException):
                errors.append("cleanup_" + type(outcome).__name__)
                cleanups.append(peer.cleanup_record or {"confirmed": False, "started": peer.process is not None,
                                                       "exit_code": peer.process.returncode if peer.process else None,
                                                       "worker_slot": peer.slot})
            else:
                cleanups.append(outcome)
    wall = time.monotonic() - started
    missing = sorted(set(oracle) - set(accepted))
    cleanup_ok = len(history) >= WORKERS and all(row["confirmed"] for row in cleanups)
    record = {
        "run_id": run_id, "condition": condition, "workload": workload["id"], "replicate": replicate,
        "sample_index": sample_index,
        "transport": plan["transport"], "taskset_sha256": workload["taskset_sha256"],
        "inputs_sha256": workload["inputs_sha256"], "plan_sha256": plan["plan_sha256"],
        "registration_sha256": REGISTRATION_SHA256,
        "source_sha256": digest_bytes(source), "expected_tasks": len(oracle),
        "completed_unique_tasks": len(accepted), "mismatch_count": len(mismatches),
        "missing_task_ids": missing, "errors": errors, "makespan_seconds": wall,
        "verified_tasks_per_second": len(accepted) / wall if wall > 0 else 0.0,
        "output_sha256": object_hash(accepted), "oracle_output_sha256": object_hash(oracle),
        "retries": retries, "duplicates_suppressed": duplicates, "attempts_observed": attempts_observed,
        "peak_inflight_tasks": peak_inflight, "cleanup_confirmed": cleanup_ok,
        "cancel_requested": cancelled.is_set(), "cancellation_observed": cancellation_observed,
        "per_worker": per_worker,
        "execution_identities": {str(slot): peer.hello["execution"] for slot, peer in enumerate(peers) if peer and peer.hello},
        "execution_namespace_ids": {str(slot): peer.hello["execution"]["execution_namespace_id"]
                                    for slot, peer in enumerate(peers) if peer and peer.hello},
        "machine_id_hashes": {str(slot): peer.hello["execution"]["machine_id_sha256"]
                              for slot, peer in enumerate(peers) if peer and peer.hello},
        "observed_execution_namespace_count": len({peer.hello["execution"]["execution_namespace_id"] for peer in peers
                                                   if peer and peer.hello and peer.hello["execution"]["execution_namespace_id"] is not None}),
        "observed_machine_id_count": len({peer.hello["execution"]["machine_id_sha256"] for peer in peers
                                          if peer and peer.hello and peer.hello["execution"]["machine_id_sha256"] is not None}),
        "identity_scope": EXECUTION_IDENTITY_SCOPE, "physical_ownership": "UNKNOWN",
        "stdin_bytes_queued": sum(peer.sent for peer in history),
        "stdout_bytes_read": sum(peer.received for peer in history),
        "input_payload_bytes": sum(peer.payload_bytes for peer in history),
        "child_exit_codes": [row["exit_code"] for row in cleanups], "cleanup": cleanups,
        "fault": fault,
    }
    record["eligible_outputs"] = record_is_eligible(record)
    events.emit("condition_result", **record)
    return record


def validate_record_identity(record):
    identities = record["execution_identities"]
    if (not isinstance(identities, dict) or set(identities) != {str(slot) for slot in range(WORKERS)}
            or record["identity_scope"] != EXECUTION_IDENTITY_SCOPE or record["physical_ownership"] != "UNKNOWN"):
        raise ProtocolError("invalid sample execution identity scope")
    for identity in identities.values():
        validate_execution_identity(identity, require_complete=record["transport"] == "ssh")
    namespace_ids = {slot: identity["execution_namespace_id"] for slot, identity in identities.items()}
    machine_ids = {slot: identity["machine_id_sha256"] for slot, identity in identities.items()}
    count = len({value for value in namespace_ids.values() if value is not None})
    if (record["execution_namespace_ids"] != namespace_ids or record["machine_id_hashes"] != machine_ids
            or type(record["observed_execution_namespace_count"]) is not int
            or record["observed_execution_namespace_count"] != count
            or type(record["observed_machine_id_count"]) is not int
            or record["observed_machine_id_count"] != len({value for value in machine_ids.values() if value is not None})
            or (record["transport"] == "ssh" and count != WORKERS)):
        raise ProtocolError("inconsistent or aliased sample execution identities")


def record_is_eligible(record):
    """Recompute eligibility from measurements; never trust a supplied PASS flag."""
    try:
        validate_record_identity(record)
        wall, count = record["makespan_seconds"], record["expected_tasks"]
        cleanup = record["cleanup"]
        if (type(wall) not in (int, float) or not math.isfinite(wall) or not 0 < wall <= CONDITION_SECONDS
                or type(count) is not int or not 0 < count <= MAX_TASKS
                or record["completed_unique_tasks"] != count or record["mismatch_count"] != 0
                or record["missing_task_ids"] != [] or record["errors"] != [] or record["cancel_requested"]
                or record["output_sha256"] != record["oracle_output_sha256"]
                or not re.fullmatch(r"[0-9a-f]{64}", record["output_sha256"])
                or not record["cleanup_confirmed"] or not isinstance(cleanup, list) or len(cleanup) < WORKERS
                or any(row.get("confirmed") is not True or row.get("started") is not True
                       or row.get("exit_code") not in (0, 75) for row in cleanup)
                or {row.get("worker_slot") for row in cleanup} != set(range(WORKERS))
                or any(row.get("execution_namespace_id") != record["execution_namespace_ids"][str(row["worker_slot"])]
                       or row.get("machine_id_sha256") != record["machine_id_hashes"][str(row["worker_slot"])]
                       or row.get("identity_fingerprint_sha256") != record["execution_identities"][str(row["worker_slot"])]["fingerprint_sha256"]
                       for row in cleanup)
                or not record["attempts_observed"]
                or any(type(value) is not int or not 1 <= value <= MAX_ATTEMPTS for value in record["attempts_observed"])
                or type(record["peak_inflight_tasks"]) is not int or not 0 < record["peak_inflight_tasks"] <= MAX_INFLIGHT):
            return False
        rate = record["verified_tasks_per_second"]
        return (type(rate) in (int, float) and math.isfinite(rate) and rate > 0
                and math.isclose(rate, count / wall, rel_tol=1e-12, abs_tol=0.0))
    except (KeyError, TypeError, ValueError, ProtocolError):
        return False


def workload_evidence(workload, oracle):
    return {"expected_tasks": len(workload["tasks"]),
            "taskset_sha256": workload["taskset_sha256"], "inputs_sha256": workload["inputs_sha256"],
            "oracle_output_sha256": object_hash(oracle)}


def comparability_error(records, plan, expected_workloads, expected_hosts):
    """Reject merged evidence before rates can be compared, even if every row says PASS."""
    try:
        validate_plan(plan, {"id": "architecture-01"})
        if plan["transport"] != "ssh":
            return "selection requires registered SSH evidence"
        if set(expected_workloads) != {row["id"] for row in WORKLOADS}:
            return "expected workload evidence is missing or unknown"
        for definition in WORKLOADS:
            fixed = make_workload(definition)
            expected = expected_workloads[definition["id"]]
            if (type(expected["expected_tasks"]) is not int or expected["expected_tasks"] != definition["tasks"]
                    or expected["taskset_sha256"] != fixed["taskset_sha256"]
                    or expected["inputs_sha256"] != fixed["inputs_sha256"]
                    or not isinstance(expected["oracle_output_sha256"], str)
                    or not re.fullmatch(r"[0-9a-f]{64}", expected["oracle_output_sha256"])):
                return "expected workload descriptors differ from the fixed tasks or inputs"
        if set(expected_hosts) != {target["name"] for target in plan["targets"]}:
            return "expected target-to-execution-identity map is incomplete"
        for identity in expected_hosts.values():
            validate_execution_identity(identity, require_complete=True)
        if len({identity["execution_namespace_id"] for identity in expected_hosts.values()}) != WORKERS:
            return "expected target-to-execution-namespace map is aliased"
        identities = {str(slot): expected_hosts[target["name"]] for slot, target in enumerate(plan["targets"])}
        schedule = execution_schedule(plan)
        if not isinstance(records, list) or len(records) != len(schedule):
            return "exactly 27 comparable samples in registered order are required"
        run_ids = set()
        for index, (record, scheduled) in enumerate(zip(records, schedule)):
            if (type(record["sample_index"]) is not int or record["sample_index"] != index
                    or type(record["replicate"]) is not int
                    or (record["replicate"], record["workload"], record["condition"]) != scheduled
                    or record["fault"] is not None):
                return "sample labels or execution order differ from the pinned schedule"
            if (not isinstance(record["run_id"], str) or not re.fullmatch(r"[0-9a-f]{32}", record["run_id"])
                    or record["run_id"] in run_ids):
                return "sample run identities are missing or reused"
            run_ids.add(record["run_id"])
            validate_record_identity(record)
            if (record["transport"] != "ssh" or record["execution_identities"] != identities
                    or any(record[field] != plan[field] for field in
                           ("source_sha256", "registration_sha256", "plan_sha256"))
                    or any(record[field] != expected_workloads[record["workload"]][field] for field in
                           ("expected_tasks", "taskset_sha256", "inputs_sha256", "oracle_output_sha256"))):
                return "sample workload, source, plan or target execution identity provenance differs"
    except (AttributeError, KeyError, TypeError, ValueError, ProtocolError):
        return "missing or malformed comparability evidence"
    return None


def prune(records, plan, expected_workloads, expected_hosts):
    error = comparability_error(records, plan, expected_workloads, expected_hosts)
    if error is not None:
        return {"prune_rule": PRUNE_RULE, "rejected": {condition: error for condition in CONDITIONS},
                "medians": {}, "ratios_to_H1": {}, "qualified": [], "preferred": None,
                "decision": "incomparable_samples", "comparability_error": error}
    medians, rejected = {}, {}
    for condition in CONDITIONS:
        rows = [row for row in records if row["condition"] == condition and row.get("fault") is None]
        expected = {(workload["id"], rep) for workload in WORKLOADS for rep in range(3)}
        if (len(rows) != 9 or {(row["workload"], row["replicate"]) for row in rows} != expected
                or any(row.get("transport") != "ssh" or not record_is_eligible(row) for row in rows)):
            rejected[condition] = "missing/incorrect outputs, execution/cleanup failure, or no four-peer SSH evidence"
            continue
        medians[condition] = {workload["id"]: statistics.median(row["verified_tasks_per_second"] for row in rows if row["workload"] == workload["id"]) for workload in WORKLOADS}
    ratios, qualified = {}, []
    if "H1" not in medians:
        return {"prune_rule": PRUNE_RULE, "rejected": rejected, "medians": medians,
                "ratios_to_H1": {}, "qualified": [], "preferred": None, "decision": "no_valid_H1_baseline"}
    for condition in ("H2", "H3"):
        if condition in medians:
            ratios[condition] = {key: medians[condition][key] / medians["H1"][key] for key in medians["H1"]}
            if sum(value >= 1.15 for value in ratios[condition].values()) >= 2 and min(ratios[condition].values()) >= 0.9:
                qualified.append(condition)
    preferred = qualified[0] if len(qualified) == 1 else ("H1" if not qualified else None)
    return {"prune_rule": PRUNE_RULE, "rejected": rejected, "medians": medians,
            "ratios_to_H1": ratios, "qualified": qualified, "preferred": preferred,
            "decision": "both_qualify_no_preregistered_tiebreak" if len(qualified) == 2 else
                        ("retain_H1_correctness_measurement_only" if not qualified else "candidate_meets_registered_threshold")}


def execution_schedule(plan):
    return [(replicate, workload, condition)
            for replicate, order in enumerate(plan["condition_orders"])
            for workload in plan["workload_order"] for condition in order]


async def run_plan(plan, events, external_cancel=None):
    events.emit("experiment_start", plan=plan, controller=host_identity(),
                identity_scope=EXECUTION_IDENTITY_SCOPE, physical_ownership="UNKNOWN",
                timing_scope="startup + input placement + execution + cleanup; oracle preparation excluded",
                byte_scope="stdin bytes queued and stdout bytes read; excludes SSH/network overhead",
                prior_art="Dask transfer costs/stimulus IDs and Ray locality are existing mechanisms; no novelty claim")
    workloads, oracles = {}, {}
    for definition in WORKLOADS:
        before = time.monotonic()
        workload = make_workload(definition)
        oracle = oracle_outputs(workload)
        workloads[definition["id"]], oracles[definition["id"]] = workload, oracle
        events.emit("oracle_prepared", workload=definition["id"], seconds=time.monotonic() - before,
                    tasks=len(oracle), taskset_sha256=workload["taskset_sha256"], output_sha256=object_hash(oracle))
    expected_workloads = {key: workload_evidence(workload, oracles[key]) for key, workload in workloads.items()}
    records, pinned_hosts = [], {}
    for sample_index, (replicate, workload_id, condition) in enumerate(execution_schedule(plan)):
        if external_cancel is not None and external_cancel.is_set():
            events.emit("experiment_cancelled", completed_conditions=len(records))
            return {"records": records, "plan": plan, "workload_evidence": expected_workloads,
                    "pinned_execution_identities": dict(pinned_hosts),
                    "selection": prune(records, plan, expected_workloads, pinned_hosts), "interrupted": True}
        record = await run_condition(plan, condition, workloads[workload_id], oracles[workload_id],
                                     events, replicate, pinned_hosts, external_cancel=external_cancel,
                                     sample_index=sample_index)
        records.append(record)
    result = {"records": records, "plan": plan, "workload_evidence": expected_workloads,
              "pinned_execution_identities": dict(pinned_hosts),
              "selection": prune(records, plan, expected_workloads, pinned_hosts),
              "interrupted": external_cancel.is_set() if external_cancel is not None else False,
              "scope": plan["scope"], "stress_run": False, "independent_observation": "master responsibility"}
    events.emit("experiment_result", selection=result["selection"], scope=plan["scope"], stress_run=False)
    return result


async def invalid_input_stress(plan, events, external_cancel=None):
    peer = PeerRPC(plan["transport"], plan["targets"][0], 0, source_bytes(), uuid.uuid4().hex, events)
    rejections, errors = [], []
    try:
        await asyncio.wait_for(peer.start(), START_SECONDS)
        payload = b"x" * (MAX_INPUT_BYTES + 1)
        cases = [(payload, 1), (b"small", MAX_ROUNDS + 1)]
        for index, (data, rounds) in enumerate(cases):
            if external_cancel is not None and external_cancel.is_set():
                raise ExperimentCancelled()
            task = {"id": "invalid-%d" % index, "input": digest_bytes(data), "nonce": 1, "rounds": rounds, "partition": 0,
                    "payload": base64.b64encode(data).decode("ascii")}
            lease = "invalid:%d" % index
            await peer.send({"op": "execute", "mode": "H1", "tasks": [task], "inputs": {}, "lease": lease, "run_id": peer.run_id}, len(data))
            response = await peer.receive(LEASE_SECONDS, external_cancel)
            rejections.append(response.get("kind") == "request_error" and response.get("lease") == lease)
    except (OSError, ValueError, ProtocolError, ExperimentCancelled, asyncio.TimeoutError) as error:
        errors.append(type(error).__name__)
    finally:
        cleanup = await peer.close(cancel=True)
    result = {"case": "invalid_and_oversized_input", "transport": plan["transport"],
              "rejections": rejections, "errors": errors, "cleanup": cleanup,
              "checks": {"both_rejected": rejections == [True, True] and not errors, "cleanup_confirmed": cleanup["confirmed"]}}
    events.emit("stress_result", **result)
    return result


async def idempotency_stress(plan, events, external_cancel=None):
    """Replay a real RPC on one live worker; cache survival is process-local."""
    workload = make_workload({"id": "replay", "tasks": 3, "payload_bytes": 128, "rounds": 64, "seed": 196631})
    oracle = oracle_outputs(workload)
    peer = PeerRPC(plan["transport"], plan["targets"][0], 0, source_bytes(), uuid.uuid4().hex, events)
    responses, errors = [[], []], []
    cancelled = external_cancel if external_cancel is not None else asyncio.Event()
    try:
        if cancelled.is_set():
            raise ExperimentCancelled()
        await asyncio.wait_for(peer.start(), START_SECONDS)
        for attempt in range(2):
            def observe(message, unused_peer):
                responses[attempt].append(message)
                events.emit("replay_observed", run_id=peer.run_id, replay=attempt,
                            task_id=message["task_id"], digest=message.get("digest"),
                            oracle_digest=oracle.get(message["task_id"]), executed=message.get("executed"))
            await peer.chunk("H2", workload["tasks"], workload["inputs"], "replay:%d" % attempt,
                             cancelled, observe)
    except (OSError, ValueError, ProtocolError, ExperimentCancelled, asyncio.TimeoutError) as error:
        errors.append(type(error).__name__)
    finally:
        cleanup = await peer.close(cancel=True)
    checks = {"both_replies_complete": [len(rows) for rows in responses] == [3, 3] and not errors,
              "oracle_matches": all(row.get("digest") == oracle.get(row["task_id"]) for rows in responses for row in rows),
              "first_computes": len(responses[0]) == 3 and all(row.get("executed") is True for row in responses[0]),
              "replay_does_not_recompute": len(responses[1]) == 3 and all(row.get("executed") is False and row.get("rounds") == 0 for row in responses[1]),
              "cleanup_confirmed": cleanup["confirmed"]}
    result = {"case": "idempotent_replay", "transport": plan["transport"], "run_id": peer.run_id,
              "scope": "real RPC replay and process-local pure-result cache; no durable or external-side-effect commit guarantee",
              "responses": responses, "errors": errors, "cleanup": cleanup, "checks": checks}
    events.emit("stress_result", **result)
    return result


async def run_stress(plan, events, external_cancel=None):
    definition = {"id": "stress", "tasks": 24, "payload_bytes": 256, "rounds": 2048, "seed": 196613}
    workload = make_workload(definition)
    oracle = oracle_outputs(workload)
    results = []
    pinned_hosts = {}
    events.emit("stress_start", plan=plan, controller=host_identity(), not_performance_samples=True,
                scope="actual subprocess/RPC failures; idempotent SHA tasks only, no external side effects")
    for condition in CONDITIONS:
        for fault in ("interrupt_once", "duplicate_results", "interrupt_always", "cancel_after_result"):
            if external_cancel is not None and external_cancel.is_set():
                events.emit("stress_cancelled", completed_cases=len(results))
                return {"stress": results, "transport": plan["transport"], "not_performance_samples": True, "interrupted": True}
            record = await run_condition(plan, condition, workload, oracle, events, expected_hosts=pinned_hosts,
                                         fault=fault, external_cancel=external_cancel)
            checks = {"cleanup_confirmed": record["cleanup_confirmed"],
                      "inflight_bounded": record["peak_inflight_tasks"] <= MAX_INFLIGHT,
                      "attempts_bounded": max(record["attempts_observed"], default=0) <= MAX_ATTEMPTS,
                      "no_oracle_mismatch": record["mismatch_count"] == 0}
            if fault == "interrupt_once":
                checks.update({"outputs_complete": record["eligible_outputs"], "retry_observed": record["retries"] >= 1,
                               "duplicate_suppressed": record["duplicates_suppressed"] >= 1, "exit_75_observed": 75 in record["child_exit_codes"]})
            elif fault == "duplicate_results":
                checks.update({"outputs_complete": record["eligible_outputs"], "duplicate_suppressed": record["duplicates_suppressed"] >= 1})
            elif fault == "interrupt_always":
                checks.update({"exhaustion_rejected": not record["eligible_outputs"] and bool(record["errors"]),
                               "three_attempts_observed": MAX_ATTEMPTS in record["attempts_observed"]})
            else:
                checks.update({"cancellation_requested": record["cancel_requested"], "real_work_observed": record["completed_unique_tasks"] >= 1,
                               "cancellation_observed": record["cancellation_observed"]})
            result = {"case": fault, "condition": condition, "transport": plan["transport"], "run_id": record["run_id"],
                      "checks": checks, "scope": "real subprocess interruption/RPC/cleanup; pure-task result deduplication, no external side effects"}
            events.emit("stress_result", **result)
            results.append(result)
    if external_cancel is not None and external_cancel.is_set():
        return {"stress": results, "transport": plan["transport"], "not_performance_samples": True, "interrupted": True}
    results.append(await invalid_input_stress(plan, events, external_cancel))
    if external_cancel is None or not external_cancel.is_set():
        results.append(await idempotency_stress(plan, events, external_cancel))
    return {"stress": results, "transport": plan["transport"], "not_performance_samples": True,
            "interrupted": external_cancel.is_set() if external_cancel is not None else False}


def exclusive_json(filename, value):
    with open(filename, "x", encoding="utf-8") as stream:
        json.dump(value, stream, sort_keys=True, indent=2, allow_nan=False)
        stream.write("\n")


async def execute_cli(args, plan):
    event_path, summary_path = Path(args.events).resolve(), Path(args.summary).resolve()
    if event_path == summary_path or event_path.exists() or summary_path.exists():
        raise ValueError("events and summary must be distinct new output paths")
    cancellation = asyncio.Event()
    loop = asyncio.get_running_loop()
    for signum in (signal.SIGINT, signal.SIGTERM):
        try:
            loop.add_signal_handler(signum, cancellation.set)
        except (NotImplementedError, RuntimeError):
            pass
    with open(args.events, "x", encoding="utf-8") as stream:
        events = Events(stream)
        result = await (run_plan(plan, events, cancellation) if args.command == "run" else run_stress(plan, events, cancellation))
    exclusive_json(args.summary, result)
    return result


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--registration", default=str(Path(__file__).resolve().parents[2] / "audit/reality/experiments.json"))
    commands = parser.add_subparsers(dest="command", required=True)
    planning = commands.add_parser("plan", help="pin four targets; no SSH or timing")
    planning.add_argument("--transport", choices=("local", "ssh"), required=True)
    planning.add_argument("--targets", help="four comma-separated registered peer names; required for SSH")
    planning.add_argument("--output", required=True)
    for name in ("run", "stress"):
        command = commands.add_parser(name)
        command.add_argument("--plan", required=True)
        command.add_argument("--events", required=True)
        command.add_argument("--summary", required=True)
    args = parser.parse_args(argv)
    try:
        registration = load_registration(args.registration)
        if args.command == "plan":
            names = args.targets.split(",") if args.targets else []
            registry = json.loads(read_bounded(REGISTRY_PATH, 2 * 1048576)) if args.transport == "ssh" else None
            plan = build_plan(args.transport, registration, names, registry)
            exclusive_json(args.output, plan)
            print(json.dumps({"event": "plan_written", "plan_sha256": plan["plan_sha256"], "targets": plan["targets"], "transport": plan["transport"]}, sort_keys=True))
            return 0
        plan = json.loads(read_bounded(args.plan, 65536))
        validate_plan(plan, registration)
        # Re-check registration at execution time; only allowlisted fields leave this function.
        if plan["transport"] == "ssh":
            current = registry_targets(json.loads(read_bounded(REGISTRY_PATH, 2 * 1048576)), [row["name"] for row in plan["targets"]])
            if current != plan["targets"]:
                raise ValueError("registered targets changed since plan creation")
        result = asyncio.run(execute_cli(args, plan))
        if args.command == "stress":
            return 0 if not result["interrupted"] and len(result["stress"]) == 14 and all(all(row["checks"].values()) for row in result["stress"]) else 2
        return 0 if not result["interrupted"] and not result["selection"]["rejected"] else 2
    except (OSError, ValueError, ProtocolError, KeyboardInterrupt) as error:
        # SSH stderr, registry rows and environment are intentionally never printed.
        print(json.dumps({"event": "controller_error", "error_type": type(error).__name__}), file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
