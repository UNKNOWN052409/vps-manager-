"""Single-head, source-bound worker-pull scheduler; no shell or network implementation.

Injection contract:
  registry() -> [{"name": ..., "host": ...}, ...]
    Supply distribute_snapshot.registered_targets, or an equally authoritative
    reader of that registry. Empty snapshots are valid here (zero workers).
  transport.inspect(Target) -> Capacity
    Called ONLY for validated registry targets. Capacity is an explicit usable
    budget, not a benchmark: include eligible=False when unavailable. snapshots
    maps staged archive SHA256 -> the exact snapshot-manifest.json files map.

Job dictionaries are the existing run_source_job input (id/scope/commands and
optional go/node/return_files). The core neither distributes source nor executes
jobs. pull() returns that job plus its required immutable snapshot manifest;
the authenticated adapter verifies/stages it, calls start() BEFORE execution,
then invokes the existing source runner. finish() takes:
  {"validation_finished": <run_source_job JSON event>,
   "packet": <decoded REALITY_PACKET_Z record from packet_worker>}
The adapter must bind worker identity to its authenticated transport. Do not use
the head's implicit relay as proof that the head ran a job: receipt node identity
must match inspect()'s host_id for the worker which reserved the capacity.

Only LEASED (unstarted) work can be stolen. Reservations include CPU, memory and
slots from pull until completion/loss. A known test failure is terminal, even
when the source runner's TRANSPORT exit status is zero. Lost started work becomes
UNCERTAIN unless explicitly retry_safe; retries consume bounded start attempts.
Stable task IDs deduplicate submission/results, not external side effects.
Budgets are admission reservations, not OS resource enforcement. The adapter
must bound/cancel processes before reclaiming physical capacity; a deadline or
lost transport alone does not prove that an external job has stopped.

Checkpoint replacement is atomic and fsynced before a mutating call returns.
An uncertain checkpoint write fail-stops the instance. Recovery invalidates all
old leases, preserves completed IDs/attempts, and requires fresh authorization
and capacity discovery. One owner process must fence this checkpoint; RLock
serializes threads only. No multi-head/exactly-once execution claim is made.
"""

from dataclasses import asdict, dataclass, field
import copy
import hashlib
from itertools import islice
import json
import math
import os
from pathlib import Path, PurePosixPath
import re
import secrets
import tempfile
import threading
import time

try:
    from packet_worker import receipt_binding, test_counts, validate_commands
except ModuleNotFoundError:
    from scripts.reality.packet_worker import receipt_binding, test_counts, validate_commands


REGISTRY_SUFFIX = ".tail42abc9.ts.net"  # distribute_snapshot.py authorized protocol
SHA = re.compile(r"[0-9a-f]{64}\Z")
IDENTIFIER = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}\Z")
TERMINAL = frozenset(("SUCCEEDED", "FAILED", "BLOCKED", "UNCERTAIN"))
STATES = TERMINAL | {"PENDING", "LEASED", "RUNNING"}
MAX_CHECKPOINT = 64 * 1024 * 1024
MAX_RECEIPT = 4 * 1024 * 1024


class SchedulerError(RuntimeError):
    pass


class Unauthorized(SchedulerError):
    pass


class RegistryUnavailable(SchedulerError):
    pass


class CheckpointError(SchedulerError):
    pass


class Conflict(ValueError):
    pass


def _require(ok, message):
    if not ok:
        raise ValueError(message)


def _integer(value, minimum, maximum, label):
    _require(type(value) is int and minimum <= value <= maximum, "invalid " + label)
    return value


def _seconds(value, minimum, maximum, label):
    _require(type(value) in (int, float) and math.isfinite(value) and
             minimum <= value <= maximum, "invalid " + label)
    return value


def _canonical(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), allow_nan=False).encode()


def _sha(value):
    return hashlib.sha256(_canonical(value)).hexdigest()


def _relative(value):
    _require(isinstance(value, str) and value and "\\" not in value and "\x00" not in value,
             "invalid snapshot-relative path")
    p = PurePosixPath(value)
    _require(not p.is_absolute() and ".." not in p.parts and str(p) == value and value != ".",
             "path escapes/aliases snapshot")
    return value


def _files(value):
    _require(isinstance(value, dict) and 1 <= len(value) <= 10000, "invalid snapshot files")
    result = {}
    for name, sha in value.items():
        _relative(name)
        _require(isinstance(sha, str) and SHA.fullmatch(sha), "invalid source SHA256")
        result[name] = sha
    return result


def _job(value, task_id):
    _require(isinstance(value, dict), "job must be a source-runner object")
    value = json.loads(_canonical(value))  # Never retain caller-owned mutable dictionaries.
    _require(len(_canonical(value)) <= 256 * 1024, "job exceeds bound")
    _require(set(value) <= {"id", "scope", "commands", "go", "node", "return_files",
                            "cohort_id", "attempt_id", "job_sha256"},
             "unsupported source job keys (files/hosts belong to the injected adapter)")
    _require(value.get("id") == task_id and isinstance(value.get("scope"), str) and value["scope"],
             "job identity/scope missing")
    commands = value.get("commands")
    _require(isinstance(commands, list) and 1 <= len(commands) <= 1000, "job commands missing/oversized")
    for command in commands:
        _require(isinstance(command, dict) and set(command) <= {
            "argv", "cwd", "timeout_seconds", "expected_exit", "required_output", "forbidden_output", "min_tests"},
            "invalid source command fields")
        argv = command.get("argv")
        _require(isinstance(argv, list) and 1 <= len(argv) <= 256 and all(
            isinstance(a, str) and a and "\x00" not in a for a in argv), "invalid command argv")
        cwd = command.get("cwd", ".")
        if cwd != ".":
            _relative(cwd)
        _seconds(command.get("timeout_seconds", 120), 0.01, 3600, "command timeout")
        _integer(command.get("expected_exit", 0), -255, 255, "expected exit")
        for key in ("required_output", "forbidden_output"):
            patterns = command.get(key, [])
            _require(isinstance(patterns, list) and len(patterns) <= 100, "invalid output patterns")
            for pattern in patterns:
                _require(isinstance(pattern, str) and len(pattern) <= 4096, "invalid output pattern")
                re.compile(pattern)
    for flag in ("go", "node"):
        _require(flag not in value or type(value[flag]) is bool, "invalid runtime flag")
    returned = value.get("return_files", [])
    _require(isinstance(returned, list) and len(returned) <= 1000, "invalid returned files")
    for filename in returned:
        _relative(filename)
    validate_commands(commands)
    if any(key in value for key in ("cohort_id", "attempt_id", "job_sha256")):
        binding = receipt_binding(value)
        _require(binding["binding_status"] == "bound" and
                 value.get("job_sha256") == binding["job_sha256"],
                 "bound jobs require cohort_id, attempt_id and canonical job_sha256")
    return value


@dataclass(frozen=True)
class Limits:
    cpu_millis: int
    memory_bytes: int
    max_parallel: int = 256
    max_workers: int = 256
    max_tasks: int = 10000

    def __post_init__(self):
        _integer(self.cpu_millis, 1, 10**9, "global CPU budget")
        _integer(self.memory_bytes, 1, 2**63 - 1, "global memory budget")
        _integer(self.max_parallel, 1, 10000, "global parallel budget")
        _integer(self.max_workers, 1, 256, "worker bound")
        _integer(self.max_tasks, 1, 10000, "task bound")


@dataclass(frozen=True)
class Target:
    name: str
    host: str


@dataclass(frozen=True)
class Capacity:
    cpu_millis: int
    memory_bytes: int
    slots: int
    host_id: str
    snapshots: dict = field(default_factory=dict)
    eligible: bool = False  # Eligibility must be explicitly asserted by inspect().
    reason: str = ""

    def normalized(self):
        _integer(self.cpu_millis, 0, 10**9, "worker CPU budget")
        _integer(self.memory_bytes, 0, 2**63 - 1, "worker memory budget")
        _integer(self.slots, 0, 10000, "worker slots")
        _require(type(self.eligible) is bool and isinstance(self.reason, str), "invalid eligibility")
        _require(isinstance(self.host_id, str) and 1 <= len(self.host_id) <= 256, "missing worker host identity")
        _require(isinstance(self.snapshots, dict) and len(self.snapshots) <= 64, "snapshot receipt bound")
        result = asdict(self)
        result["snapshots"] = {}
        for archive, files in self.snapshots.items():
            _require(isinstance(archive, str) and SHA.fullmatch(archive), "invalid staged archive hash")
            result["snapshots"][archive] = _files(files)
        if self.eligible:
            _require(self.cpu_millis > 0 and self.memory_bytes > 0 and self.slots > 0,
                     "eligible capacity must have positive explicit budgets")
        return result


@dataclass(frozen=True)
class Task:
    id: str
    job: dict
    archive_sha256: str
    source_files: dict
    cpu_millis: int
    memory_bytes: int
    priority: int = 0  # Larger values are scheduled first; arrival order breaks ties.
    depends_on: tuple = ()
    timeout_seconds: float = 120
    max_attempts: int = 1
    retry_safe: bool = False

    def normalized(self):
        _require(isinstance(self.id, str) and IDENTIFIER.fullmatch(self.id), "invalid task ID")
        _require(isinstance(self.archive_sha256, str) and SHA.fullmatch(self.archive_sha256), "invalid archive hash")
        _integer(self.cpu_millis, 1, 10**9, "task CPU budget")
        _integer(self.memory_bytes, 1, 2**63 - 1, "task memory budget")
        _integer(self.priority, -10**9, 10**9, "priority")
        _seconds(self.timeout_seconds, 0.01, 3600, "task deadline")
        _integer(self.max_attempts, 1, 8, "max attempts")
        _require(type(self.retry_safe) is bool, "retry safety must be explicit boolean")
        _require(isinstance(self.depends_on, (tuple, list)) and len(self.depends_on) <= 10000 and all(
            isinstance(x, str) and IDENTIFIER.fullmatch(x) for x in self.depends_on), "invalid dependencies")
        _require(len(set(self.depends_on)) == len(self.depends_on) and self.id not in self.depends_on,
                 "duplicate/self dependency")
        result = asdict(self)
        result.update(job=_job(self.job, self.id), source_files=_files(self.source_files),
                      depends_on=sorted(self.depends_on))
        return result


class ElasticScheduler:
    """Durable state machine. Registry/capacity callbacks must be I/O-bounded by caller.

    stop_on_uncertain opts into a checkpoint-bound admission fence for unsafe work.
    Existing RUNNING acknowledgements/completions remain usable behind the fence.
    """

    def __init__(self, checkpoint, registry, transport, limits, *, clock=time.time,
                 lease_seconds=30, registry_ttl_seconds=30, stop_on_uncertain=False):
        _require(isinstance(limits, Limits) and callable(registry) and callable(transport.inspect),
                 "limits, registry reader and injected capacity inspector required")
        _require(type(stop_on_uncertain) is bool, "stop_on_uncertain must be boolean")
        _seconds(lease_seconds, 0.01, 300, "unstarted lease timeout")
        _seconds(registry_ttl_seconds, 0.01, 300, "registry freshness TTL")
        self.path, self.registry, self.transport = Path(checkpoint), registry, transport
        self.limits, self.clock = limits, clock
        self.lease_seconds, self.registry_ttl = lease_seconds, registry_ttl_seconds
        self.lock, self.broken = threading.RLock(), False
        self.state = {"tasks": {}, "workers": {}, "sequence": 0, "discovered_at": None,
                      "registry_error": "fresh discovery required", "limits": asdict(limits),
                      "lease_seconds": lease_seconds, "registry_ttl_seconds": registry_ttl_seconds,
                      "stop_on_uncertain": stop_on_uncertain}
        if self.path.exists():
            raise FileExistsError("checkpoint exists; use ElasticScheduler.recover")
        self._save()

    @classmethod
    def recover(cls, checkpoint, registry, transport, *, clock=time.time, stop_on_uncertain=None):
        """Preserve stored policy; an explicit expected policy must match before any write."""
        path = Path(checkpoint)
        _require(path.stat().st_size <= MAX_CHECKPOINT, "checkpoint exceeds bound")
        envelope = json.loads(path.read_text(encoding="utf-8"))
        _require(envelope.get("schema") == 1 and isinstance(envelope.get("data"), dict)
                 and envelope.get("sha256") == _sha(envelope["data"]), "checkpoint checksum/schema mismatch")
        state = envelope["data"]
        stored_policy = state.get("stop_on_uncertain", False)  # Legacy checkpoints are permissive.
        _require(type(stored_policy) is bool, "invalid recovered stop_on_uncertain policy")
        if stop_on_uncertain is not None:
            _require(type(stop_on_uncertain) is bool, "stop_on_uncertain must be boolean")
            _require(stop_on_uncertain == stored_policy, "checkpoint admission policy mismatch")
        state["stop_on_uncertain"] = stored_policy
        obj = cls.__new__(cls)
        obj.path, obj.registry, obj.transport, obj.clock = path, registry, transport, clock
        obj.limits = Limits(**state["limits"])
        obj.lease_seconds = _seconds(state["lease_seconds"], 0.01, 300, "lease timeout")
        obj.registry_ttl = _seconds(state["registry_ttl_seconds"], 0.01, 300, "registry TTL")
        obj.lock, obj.broken, obj.state = threading.RLock(), False, state
        _require(callable(registry) and callable(transport.inspect), "injected transport/registry required")
        _require(isinstance(state.get("tasks"), dict) and len(state["tasks"]) <= obj.limits.max_tasks,
                 "invalid recovered tasks")
        _integer(state["sequence"], 0, obj.limits.max_tasks, "checkpoint sequence")
        _require(state["sequence"] == len(state["tasks"]), "inconsistent checkpoint sequence")
        sequences = set()
        for key, record in state["tasks"].items():
            spec = Task(**record["spec"]).normalized()
            _require(key == spec["id"] and record["fingerprint"] == _sha(spec), "task identity/fingerprint mismatch")
            _require(record.get("state") in STATES, "unknown recovered task state")
            _integer(record["attempts"], 0, spec["max_attempts"], "recovered attempts")
            _integer(record["sequence"], 0, max(0, state["sequence"] - 1), "task sequence")
            _require(record["sequence"] not in sequences, "duplicate task sequence")
            sequences.add(record["sequence"])
            _require(isinstance(record.get("history"), list) and len(record["history"]) <= 16,
                     "invalid bounded task history")
            _require(spec["cpu_millis"] <= obj.limits.cpu_millis and
                     spec["memory_bytes"] <= obj.limits.memory_bytes, "recovered task exceeds global budget")
            if record["state"] in ("PENDING", "LEASED"):
                _require(record["attempts"] < spec["max_attempts"], "recovered ready task exhausted attempts")
            if record["state"] in ("RUNNING", "SUCCEEDED", "UNCERTAIN"):
                _require(record["attempts"] > 0, "recovered execution has no attempt")
            lease = record.get("lease")
            if record["state"] in ("LEASED", "RUNNING"):
                _require(isinstance(lease, dict) and isinstance(lease.get("worker"), str) and
                         re.fullmatch(r"[A-Za-z0-9_.-]{1,80}", lease["worker"]) and
                         isinstance(lease.get("token"), str) and re.fullmatch(r"[0-9a-f]{48}", lease["token"])
                         and isinstance(lease.get("host_id"), str) and 1 <= len(lease["host_id"]) <= 256,
                         "invalid recovered lease identity")
                _seconds(lease.get("expires_at"), 0, 10**12, "recovered lease deadline")
            else:
                _require(lease is None, "inactive recovered task retains a lease")
            completion = record.get("completion")
            if completion is not None:
                _require(isinstance(completion, dict) and isinstance(completion.get("worker"), str) and
                         re.fullmatch(r"[A-Za-z0-9_.-]{1,80}", completion["worker"]) and
                         isinstance(completion.get("token"), str) and
                         re.fullmatch(r"[0-9a-f]{48}", completion["token"]) and
                         isinstance(completion.get("receipt_sha256"), str) and
                         SHA.fullmatch(completion["receipt_sha256"]) and
                         type(completion.get("all_expected")) is bool and
                         record["state"] == ("SUCCEEDED" if completion["all_expected"] else "FAILED"),
                         "invalid recovered completion")
            _require(record["state"] != "SUCCEEDED" or completion is not None,
                     "recovered success lacks source-bound completion")
            record["spec"] = spec
        obj._acyclic(state["tasks"])
        # Never trust prior authorization/capacity snapshots after a restart.
        state.update(workers={}, discovered_at=None, registry_error="fresh discovery required after recovery")
        for record in state["tasks"].values():
            if record["state"] in ("LEASED", "RUNNING"):
                obj._lose(record, "head recovery invalidated prior lease")
        obj._block_dependencies()
        obj._save()
        return obj

    def _now(self):
        return _seconds(self.clock(), 0, 10**12, "clock")

    def _save(self):
        temporary = None
        try:
            data = _canonical({"schema": 1, "data": self.state, "sha256": _sha(self.state)})
            _require(len(data) <= MAX_CHECKPOINT, "checkpoint exceeds bound")
            descriptor, temporary = tempfile.mkstemp(prefix="." + self.path.name + ".", dir=self.path.parent)
            with os.fdopen(descriptor, "wb") as stream:
                stream.write(data)
                stream.flush()
                os.fsync(stream.fileno())
            os.replace(temporary, self.path)
            temporary = None
            if os.name == "posix":
                descriptor = os.open(self.path.parent, os.O_RDONLY | getattr(os, "O_DIRECTORY", 0))
                try:
                    os.fsync(descriptor)
                finally:
                    os.close(descriptor)
        except Exception as exc:
            self.broken = True
            raise CheckpointError("checkpoint durability uncertain; recover a fenced instance") from exc
        finally:
            if temporary is not None:
                try:
                    os.unlink(temporary)
                except FileNotFoundError:
                    pass

    def _change(self, callback):
        with self.lock:
            if self.broken:
                raise CheckpointError("instance fail-stopped; recovery required")
            try:
                result = callback()
            except Exception:
                self._save()  # Also persist expirations/revocations preceding a rejected call.
                raise
            self._save()
            return result

    @staticmethod
    def _acyclic(tasks):
        parents, children = {}, {key: [] for key in tasks}
        for key, record in tasks.items():
            deps = record["spec"]["depends_on"]
            _require(all(dep in tasks for dep in deps), "unknown dependency")
            parents[key] = len(deps)
            for dep in deps:
                children[dep].append(key)
        ready = [key for key, count in parents.items() if count == 0]
        visited = 0
        while ready:
            key = ready.pop()
            visited += 1
            for child in children[key]:
                parents[child] -= 1
                if parents[child] == 0:
                    ready.append(child)
        _require(visited == len(tasks), "dependency cycle")

    def submit(self, tasks):
        """Atomic batch, permitting dependencies within the same batch. Return new IDs."""
        normalized = [task.normalized() for task in islice(tasks, self.limits.max_tasks + 1)]
        _require(len(normalized) <= self.limits.max_tasks, "task batch exceeds bound")
        def apply():
            combined = dict(self.state["tasks"])
            added = []
            for spec in normalized:
                key, fingerprint = spec["id"], _sha(spec)
                if key in combined:
                    if combined[key]["fingerprint"] != fingerprint:
                        raise Conflict("task ID already bound to different immutable job: " + key)
                    continue
                _require(spec["cpu_millis"] <= self.limits.cpu_millis and
                         spec["memory_bytes"] <= self.limits.memory_bytes, "task exceeds global resource budget")
                combined[key] = {"spec": spec, "fingerprint": fingerprint, "state": "PENDING",
                                 "attempts": 0, "sequence": self.state["sequence"] + len(added),
                                 "lease": None, "completion": None, "history": []}
                added.append(key)
            _require(len(combined) <= self.limits.max_tasks, "task count exceeds bound")
            self._acyclic(combined)
            self.state["tasks"] = combined
            self.state["sequence"] += len(added)
            self._block_dependencies()
            return added
        return self._change(apply)

    def _history(self, record, reason):
        record["history"].append({"at": self._now(), "reason": str(reason)[:512],
                                  "attempts": record["attempts"], "prior_state": record["state"]})
        del record["history"][:-16]

    def _lose(self, record, reason):
        self._history(record, reason)
        if record["state"] == "RUNNING":
            if not record["spec"]["retry_safe"]:
                record["state"] = "UNCERTAIN"
            elif record["attempts"] >= record["spec"]["max_attempts"]:
                record["state"] = "FAILED"
            else:
                record["state"] = "PENDING"
        else:
            record["state"] = "PENDING"  # Unstarted claims never consume an execution attempt.
        record["lease"] = None

    def _block_dependencies(self):
        # Bounded iterative propagation also supports deep DAGs without recursion.
        changed = True
        while changed:
            changed = False
            for record in self.state["tasks"].values():
                if record["state"] == "PENDING" and any(self.state["tasks"][dep]["state"] in
                        ("FAILED", "BLOCKED", "UNCERTAIN") for dep in record["spec"]["depends_on"]):
                    record["state"] = "BLOCKED"
                    changed = True

    def _expire(self, now):
        for record in self.state["tasks"].values():
            if record["state"] in ("LEASED", "RUNNING") and now >= record["lease"]["expires_at"]:
                self._lose(record, "lease/execution deadline expired; external execution may be uncertain")
        self._block_dependencies()

    def tick(self):
        return self._change(lambda: self._expire(self._now()))

    def rediscover(self):
        """Authoritative replacement; malformed/unreadable registries revoke access."""
        def apply():
            self._expire(self._now())
            try:
                rows = self.registry()
                _require(isinstance(rows, (list, tuple)) and len(rows) <= self.limits.max_workers,
                         "authorized registry exceeds bound/is not a list")
                targets, hosts = {}, set()
                for row in rows:
                    _require(isinstance(row, dict), "invalid registry entry")
                    name, host = row.get("name"), row.get("host")
                    _require(isinstance(name, str) and re.fullmatch(r"[A-Za-z0-9_.-]{1,80}", name),
                             "invalid registered worker name")
                    _require(isinstance(host, str) and re.fullmatch(
                        r"[A-Za-z0-9][A-Za-z0-9-]{0,62}" + re.escape(REGISTRY_SUFFIX), host),
                        "unsafe/unregistered host format")
                    _require(name not in targets and host not in hosts, "aliased registry worker")
                    targets[name], hosts = Target(name, host), hosts | {host}
            except Exception as exc:
                self.state.update(workers={}, discovered_at=None, registry_error=type(exc).__name__)
                for record in self.state["tasks"].values():
                    if record["state"] in ("LEASED", "RUNNING"):
                        self._lose(record, "authorized registry unavailable/revoked")
                self._block_dependencies()
                raise RegistryUnavailable("authorized registry unavailable; all worker access revoked") from exc
            previous, workers = self.state["workers"], {}
            for target in targets.values():
                try:
                    capacity = self.transport.inspect(target)
                    _require(isinstance(capacity, Capacity), "inspector must return explicit Capacity")
                    workers[target.name] = {"target": asdict(target), "capacity": capacity.normalized()}
                except Exception as exc:
                    workers[target.name] = {"target": asdict(target), "capacity": None,
                                             "blocked": "capacity unavailable: " + type(exc).__name__}
            identities = {}
            for name, worker in workers.items():
                if worker.get("capacity"):
                    identities.setdefault(worker["capacity"]["host_id"], set()).add(name)
            # A failed inspection does not prove that an active execution namespace is free.
            for record in self.state["tasks"].values():
                if record["state"] in ("LEASED", "RUNNING"):
                    lease = record["lease"]
                    identities.setdefault(lease["host_id"], set()).add(lease["worker"])
            for aliases in identities.values():
                if len(aliases) > 1:
                    for name in aliases:
                        if name in workers:
                            workers[name].update(capacity=None, blocked="duplicate execution namespace identity")
            for record in self.state["tasks"].values():
                if record["state"] not in ("LEASED", "RUNNING"):
                    continue
                name = record["lease"]["worker"]
                old, new = previous.get(name), workers.get(name)
                replaced = new and ((old and old["target"] != new["target"]) or
                    (new.get("capacity") and
                     record["lease"]["host_id"] != new["capacity"]["host_id"]))
                if new is None or replaced:
                    self._lose(record, "worker authorization/identity removed or replaced")
                elif record["state"] == "LEASED" and (not new.get("capacity") or not new["capacity"]["eligible"]):
                    self._lose(record, "unstarted worker no longer eligible")
            self.state.update(workers=workers, discovered_at=self._now(), registry_error=None)
            self._block_dependencies()
            return {name: {"eligible": bool(w.get("capacity") and w["capacity"]["eligible"]),
                           "blocked": w.get("blocked", "")} for name, w in workers.items()}
        return self._change(apply)

    def _authorized(self, name, now, *, require_capacity=True):
        discovered = self.state["discovered_at"]
        if discovered is None or not 0 <= now - discovered < self.registry_ttl:
            raise RegistryUnavailable("fresh authorized registry discovery required")
        worker = self.state["workers"].get(name)
        if worker is None:
            raise Unauthorized("worker is not in the current authorized registry")
        if require_capacity and (not worker.get("capacity") or not worker["capacity"]["eligible"]):
            raise Unauthorized("worker lacks explicit eligible capacity")
        return worker

    def _usage(self, name=None, excluding=None):
        cpu = memory = slots = 0
        for key, record in self.state["tasks"].items():
            if key == excluding or record["state"] not in ("LEASED", "RUNNING"):
                continue
            if name is not None and record["lease"]["worker"] != name:
                continue
            cpu += record["spec"]["cpu_millis"]
            memory += record["spec"]["memory_bytes"]
            slots += 1
        return cpu, memory, slots

    def _fits(self, name, record, *, excluding=None):
        capacity, spec = self.state["workers"][name]["capacity"], record["spec"]
        if capacity["snapshots"].get(spec["archive_sha256"]) != spec["source_files"]:
            return False  # Staged source unavailable/mismatched is never implicit eligibility.
        cpu, memory, slots = self._usage(name, excluding)
        total_cpu, total_memory, total_slots = self._usage(excluding=excluding)
        return (cpu + spec["cpu_millis"] <= capacity["cpu_millis"] and
                memory + spec["memory_bytes"] <= capacity["memory_bytes"] and slots < capacity["slots"] and
                total_cpu + spec["cpu_millis"] <= self.limits.cpu_millis and
                total_memory + spec["memory_bytes"] <= self.limits.memory_bytes and
                total_slots < self.limits.max_parallel)

    def _lease_view(self, record):
        return copy.deepcopy({"task_id": record["spec"]["id"], "idempotency_key": record["spec"]["id"],
            "worker": record["lease"]["worker"], "token": record["lease"]["token"],
            "host_id": record["lease"]["host_id"],
            "attempt": record["attempts"] if record["state"] == "RUNNING" else record["attempts"] + 1,
            "state": record["state"], "expires_at": record["lease"]["expires_at"], "job": record["spec"]["job"],
            "snapshot_manifest": {"archive_sha256": record["spec"]["archive_sha256"],
                                  "files": record["spec"]["source_files"]},
            "cpu_millis": record["spec"]["cpu_millis"], "memory_bytes": record["spec"]["memory_bytes"]})

    def _admission_blocked(self):
        # Called only inside _change: expiry/revocation and admission share one lock.
        return self.state["stop_on_uncertain"] and any(
            record["state"] == "UNCERTAIN" and not record["spec"]["retry_safe"]
            for record in self.state["tasks"].values())

    def pull(self, worker, *, steal_unstarted=True):
        def apply():
            now = self._now()
            self._expire(now)
            self._authorized(worker, now)
            if self._admission_blocked():
                return None
            ordered = sorted(self.state["tasks"].values(), key=lambda r: (-r["spec"]["priority"], r["sequence"]))
            ready = [r for r in ordered if r["state"] == "PENDING" and all(
                self.state["tasks"][dep]["state"] == "SUCCEEDED" for dep in r["spec"]["depends_on"])]
            stealable = [r for r in ordered if steal_unstarted and r["state"] == "LEASED" and
                         r["lease"]["worker"] != worker]
            for record in ready + stealable:
                excluding = record["spec"]["id"] if record["state"] == "LEASED" else None
                if not self._fits(worker, record, excluding=excluding):
                    continue
                if excluding is not None:
                    self._history(record, "unstarted claim stolen; old token fenced")
                record.update(state="LEASED", lease={"worker": worker, "token": secrets.token_hex(24),
                    "host_id": self.state["workers"][worker]["capacity"]["host_id"],
                    "expires_at": now + self.lease_seconds})
                return self._lease_view(record)
            return None
        return self._change(apply)

    def start(self, worker, task_id, token):
        def apply():
            now = self._now()
            self._expire(now)
            self._authorized(worker, now)
            record = self.state["tasks"].get(task_id)
            if not self._owns(record, worker, token):
                return None
            if record["state"] == "RUNNING":
                return self._lease_view(record)  # Idempotent acknowledgement, no new attempt/deadline.
            if self._admission_blocked():
                return None
            if not self._fits(worker, record, excluding=task_id):
                self._lose(record, "capacity/source availability changed before start")
                return None
            _require(record["attempts"] < record["spec"]["max_attempts"], "execution attempts exhausted")
            record["attempts"] += 1
            record["state"] = "RUNNING"
            record["lease"]["expires_at"] = now + record["spec"]["timeout_seconds"]
            return self._lease_view(record)
        return self._change(apply)

    @staticmethod
    def _owns(record, worker, token):
        return bool(record and record["state"] in ("LEASED", "RUNNING") and
                    record["lease"]["worker"] == worker and record["lease"]["token"] == token)

    def worker_failed(self, worker, reason="adapter confirmed transport loss"):
        """Does not cancel external processes; retry-safe is the caller's explicit policy."""
        def apply():
            self._authorized(worker, self._now(), require_capacity=False)
            self.state["workers"][worker].update(capacity=None, blocked="worker failed; rediscovery required")
            for record in self.state["tasks"].values():
                if record["state"] in ("LEASED", "RUNNING") and record["lease"]["worker"] == worker:
                    self._lose(record, reason)
            self._block_dependencies()
        return self._change(apply)

    @staticmethod
    def _verify_receipt(record, receipt):
        _require(len(_canonical(receipt)) <= MAX_RECEIPT, "receipt exceeds bound")
        _require(isinstance(receipt, dict), "receipt is not an object")
        event, packet, spec = receipt.get("validation_finished"), receipt.get("packet"), record["spec"]
        _require(isinstance(event, dict) and isinstance(packet, dict), "source-bound event/packet missing")
        host_id = record["lease"]["host_id"]
        _require(event.get("event") == "validation_finished" and event.get("job") == spec["id"] and
                 event.get("archive_sha256") == spec["archive_sha256"] and event.get("node") == host_id,
                 "validation event identity/archive mismatch")
        _require(packet.get("schema") == 1 and packet.get("scope") == spec["job"]["scope"] and
                 packet.get("id") == spec["id"] and packet.get("node") == host_id,
                 "packet identity mismatch (including implicit head relay)")
        bound = any(key in spec["job"] for key in ("cohort_id", "attempt_id", "job_sha256"))
        if bound:
            binding = receipt_binding(spec["job"])
            _require(binding["binding_status"] == "bound" and
                     all(packet.get(key) == value and event.get(key) == value
                         for key, value in binding.items()), "receipt cohort/attempt/job binding mismatch")
            _require(packet.get("archive_sha256") == spec["archive_sha256"], "packet archive mismatch")
        setup_error = packet.get("setup_error")
        _require(setup_error is None or (isinstance(setup_error, str) and bool(setup_error)),
                 "invalid runner setup error")
        # The real runner can fail during setup/command launch/final-source reads.
        # Its initial source manifest still binds a known failure; it cannot pass.
        for field_name in (("source",) if setup_error else ("source", "final_source")):
            rows = packet.get(field_name)
            _require(isinstance(rows, list) and len(rows) == len(spec["source_files"]), "source evidence incomplete")
            _require(all(isinstance(row, dict) and isinstance(row.get("path"), str) for row in rows),
                     "invalid source evidence rows")
            files = {row["path"]: row.get("sha256") for row in rows}
            _require(len(files) == len(rows) and files == spec["source_files"], "source evidence mismatch")
        commands = packet.get("commands")
        _require(isinstance(commands, list) and len(commands) <= len(spec["job"]["commands"]), "command evidence invalid")
        matched = []
        for observed, expected in zip(commands, spec["job"]["commands"]):
            _require(isinstance(observed, dict) and observed.get("argv") == expected["argv"], "command identity mismatch")
            _require(observed.get("cwd") == expected.get("cwd", ".") or
                     ("cwd" not in observed and observed.get("timed_out") is True and
                      observed.get("exit_code") is None), "command directory mismatch")
            _require(all(observed.get(k) is None or isinstance(observed.get(k), str) for k in ("stdout", "stderr")),
                     "invalid command output")
            output = (observed.get("stdout") or "") + (observed.get("stderr") or "")
            counts = test_counts(expected, observed)
            coverage_ok = not counts or counts["format"] != "python-unittest" or counts.get("tests_run") != 0
            if "min_tests" in expected:
                coverage_ok = bool(counts and counts.get("valid") and
                                   counts.get("tests_executed", 0) >= expected["min_tests"])
            if counts is not None and (bound or "min_tests" in expected):
                _require(observed.get("test_counts") == counts, "test-count evidence differs from packet_worker")
            ok = (type(observed.get("exit_code")) is int and observed["exit_code"] == expected.get("expected_exit", 0)
                  and not observed.get("timed_out")
                  and coverage_ok
                  and all(re.search(p, output) for p in expected.get("required_output", []))
                  and not any(re.search(p, output) for p in expected.get("forbidden_output", [])))
            _require((setup_error and "matches_expectation" not in observed) or
                     observed.get("matches_expectation") is ok, "command verdict disagrees with actual evidence")
            matched.append(ok)
        ok = bool(commands) and len(commands) == len(spec["job"]["commands"]) and all(matched) and not setup_error
        _require(type(packet.get("all_expected")) is bool and packet["all_expected"] is ok
                 and type(event.get("all_expected")) is bool and event["all_expected"] is ok,
                 "source validation aggregate disagrees with evidence")
        return ok

    def finish(self, worker, task_id, token, receipt):
        """Return receipt acceptance, NOT test success; inspect task state/completion.

        Accepted failing evidence returns True and records FAILED/all_expected=False.
        Invalid evidence raises ValueError; stale/unknown lease evidence returns False.
        """
        def apply():
            now = self._now()
            self._expire(now)
            self._authorized(worker, now, require_capacity=False)
            record = self.state["tasks"].get(task_id)
            if record is None:
                return False
            done = record.get("completion")
            if done and done["worker"] == worker and done["token"] == token:
                if done["receipt_sha256"] != _sha(receipt):
                    raise Conflict("completed lease received conflicting duplicate evidence")
                return True
            if not self._owns(record, worker, token) or record["state"] != "RUNNING":
                return False  # Late/stolen/pre-start result cannot release another reservation.
            success = self._verify_receipt(record, receipt)
            record["completion"] = {"worker": worker, "token": token, "receipt_sha256": _sha(receipt),
                                     "all_expected": success}
            self._history(record, "source-bound validation succeeded" if success else "known validation failure; not retried")
            record.update(state="SUCCEEDED" if success else "FAILED", lease=None)
            self._block_dependencies()
            return True
        return self._change(apply)

    def snapshot(self):
        """Read-only diagnostic copy; no performance/external-execution verdict."""
        with self.lock:
            result = copy.deepcopy(self.state)
            cpu, memory, slots = self._usage()
            result.update(reserved_cpu_millis=cpu, reserved_memory_bytes=memory, reserved_slots=slots,
                          durable=not self.broken, exactly_once_external=False)
            return result
