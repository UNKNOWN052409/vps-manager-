#!/usr/bin/env python3
"""Fresh, single-attempt Linux validation: job, build, and strict infrastructure probe.

Run on an explicitly authorized cluster peer, not on the Windows laptop. No SSH,
downloads, dependency installation, cluster scheduling, or legacy authorization
runner is performed here. Plans use /source, /toolchain, /gomod and /work paths.
Exit codes: 0 PASS, 1 FAIL, 3 BLOCKED (required runtime/evidence unavailable).
"""
from __future__ import annotations

import argparse
import ctypes
import datetime as dt
import errno
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import platform
import re
import shutil
import signal
import stat
import subprocess
import sys
import tempfile
import threading
import time


HEX = re.compile(r"[0-9a-f]{64}\Z")
JOB_ID = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.-]{0,95}\Z")
MIB = 1024 * 1024
LAUNCH_MARKER = "OBJECTIVE_LAUNCH_PROOF "
WORKER_MARKER = "OBJECTIVE_ROOTLESS_PROOF "
CAP_FIELDS = ("CapEff", "CapPrm", "CapInh", "CapAmb")


class Blocked(Exception):
    """A prerequisite is unavailable; never a successful skip."""


def require(condition, message):
    if not condition:
        raise ValueError(message)


def now():
    return dt.datetime.now(dt.timezone.utc).isoformat()


def sha_file(path):
    result = hashlib.sha256()
    with Path(path).open("rb") as stream:
        for block in iter(lambda: stream.read(MIB), b""):
            result.update(block)
    return result.hexdigest()


def write_json(path, value):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("x", encoding="utf-8") as stream:
        json.dump(value, stream, indent=2, sort_keys=True)
        stream.write("\n")


def read_json(path, limit=8 * MIB):
    path = Path(path)
    require(path.is_file() and not path.is_symlink(), "missing/linked JSON: " + str(path))
    require(path.stat().st_size <= limit, "JSON exceeds bound: " + str(path))
    return json.loads(path.read_text(encoding="utf-8-sig"))


def file_record(path):
    path = Path(path)
    require(path.is_file() and not path.is_symlink(), "missing/linked output: " + str(path))
    return {"path": str(path), "bytes": path.stat().st_size, "sha256": sha_file(path)}


def load_helper(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    require(spec is not None and spec.loader is not None, "helper is not importable")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def text(path):
    try:
        return Path(path).read_text().strip()
    except OSError:
        return None


def identity():
    fields = dict(line.split(":", 1) for line in
                  Path("/proc/self/status").read_text().splitlines() if ":" in line)
    return {"pid": os.getpid(), "ppid": os.getppid(),
            "uids": list(os.getresuid()), "gids": list(os.getresgid()),
            "groups": os.getgroups(),
            **{key: int(fields.get(key, "0"), 16) for key in CAP_FIELDS + ("CapBnd",)},
            "NoNewPrivs": int(fields.get("NoNewPrivs", "0")),
            "affinity": sorted(os.sched_getaffinity(0)),
            "namespaces": {name: os.readlink("/proc/self/ns/" + name) for name in
                           ("user", "mnt", "pid", "net", "ipc", "uts", "cgroup")},
            "uid_map": text("/proc/self/uid_map"), "gid_map": text("/proc/self/gid_map"),
            "cgroup": text("/proc/self/cgroup")}


def private_identity(proof, expected):
    require(proof["uids"] == [expected["uid"]] * 3 and expected["uid"] > 0,
            "non-root real/effective/saved UID required")
    require(proof["gids"] == [expected["gid"]] * 3 and expected["gid"] > 0,
            "non-root real/effective/saved GID required")
    require(not proof["groups"] and all(proof[key] == 0 for key in CAP_FIELDS),
            "supplementary groups or active capabilities remain")
    require(proof["NoNewPrivs"] == 1, "no-new-privileges required")
    require(proof["affinity"] == expected["cpus"] and 1 <= len(proof["affinity"]) <= 2,
            "CPU affinity exceeds or differs from the selected CPUs")


def launcher(config_path):
    """SOURCE10's privilege-drop pattern, with no import of its gated runner."""
    import resource

    config = read_json(config_path)
    parent = os.getppid()
    os.umask(0o077)
    libc = ctypes.CDLL(None, use_errno=True)
    if os.geteuid() == 0:
        os.setgroups([])
        os.setresgid(config["gid"], config["gid"], config["gid"])
        os.setresuid(config["uid"], config["uid"], config["uid"])
    else:
        require(os.getresuid() == (config["uid"],) * 3 and
                os.getresgid() == (config["gid"],) * 3, "cannot change unprivileged identity")
        require(not os.getgroups(), "unprivileged launcher cannot clear supplementary groups")
    # Follow the working SOURCE10 pattern: no active/inheritable/ambient caps
    # before bwrap. Keep the non-active bounding set until bwrap initializes its
    # new user/network namespaces; --cap-drop ALL removes it before the worker.
    class Header(ctypes.Structure):
        _fields_ = [("version", ctypes.c_uint32), ("pid", ctypes.c_int)]

    class CapData(ctypes.Structure):
        _fields_ = [("effective", ctypes.c_uint32), ("permitted", ctypes.c_uint32),
                    ("inheritable", ctypes.c_uint32)]

    header, data = Header(0x20080522, 0), (CapData * 2)()
    require(libc.capset(ctypes.byref(header), ctypes.byref(data)) == 0, "capset clear failed")
    require(libc.prctl(47, 4, 0, 0, 0) == 0, "ambient capability clear failed")
    require(libc.prctl(38, 1, 0, 0, 0) == 0, "no-new-privileges failed")
    require(libc.prctl(1, signal.SIGKILL, 0, 0, 0) == 0, "parent-death signal failed")
    require(os.getppid() == parent, "launcher parent changed")
    os.sched_setaffinity(0, config["cpus"])
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    old_soft, old_hard = resource.getrlimit(resource.RLIMIT_CPU)
    hard = 2 * config["seconds"] + 4
    if old_hard != resource.RLIM_INFINITY:
        hard = min(hard, old_hard)
    resource.setrlimit(resource.RLIMIT_CPU, (min(2 * config["seconds"] + 2, hard), hard))
    proof = identity()
    private_identity(proof, config)
    proof["cpu_rlimit"] = resource.getrlimit(resource.RLIMIT_CPU)
    print(LAUNCH_MARKER + json.dumps(proof, sort_keys=True), file=sys.stderr, flush=True)
    os.execve(config["argv"][0], config["argv"], config["env"])


def readonly_mount(path):
    path = Path(path)
    require(os.statvfs(path).f_flag & os.ST_RDONLY, "mount is not read-only: " + str(path))
    # EACCES alone would only prove Unix file permissions, not a read-only mount.
    probe = path / (".objective-readonly-" + str(os.getpid()))
    try:
        descriptor = os.open(probe, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    except OSError as error:
        require(error.errno == errno.EROFS, "mount write was not rejected with EROFS: " + str(path))
    else:
        os.close(descriptor)
        probe.unlink()
        raise ValueError("read-only mount accepted a write: " + str(path))
    return {"path": str(path), "statvfs_readonly": True, "write_errno": errno.EROFS}


def rootless_proof(config):
    proof = identity()
    private_identity(proof, config)
    require(proof["CapBnd"] == 0, "sandbox capability bounding set is not empty")
    for namespace in ("user", "mnt", "pid", "net", "ipc", "uts"):
        require(proof["namespaces"][namespace] != config["parent_namespaces"][namespace],
                "namespace was inherited: " + namespace)
    interfaces = [line.split(":", 1)[0].strip() for line in
                  Path("/proc/net/dev").read_text().splitlines()[2:]]
    require(interfaces == ["lo"], "network namespace is not loopback-only")
    proof["interfaces"] = interfaces
    proof["mounts"] = [readonly_mount(path) for path in config["readonly_directories"]]
    proof["mountinfo"] = text("/proc/self/mountinfo")
    for name, expected in config["helper_hashes"].items():
        require(sha_file(Path("/runner") / name) == expected, "staged helper changed: " + name)
    return proof


def verified_runner_result(config):
    job = config["job"]
    output = Path("/work/result")
    receipt = read_json(output / (job["id"] + ".json"))
    log = file_record(output / (job["id"] + ".log"))
    expected = config["source_manifest_sha256"]
    before = receipt.get("source_sha256_before", receipt.get("source_manifest_sha256_before"))
    after = receipt.get("source_sha256_after", receipt.get("source_manifest_sha256_after"))
    require(receipt.get("status") == "PASS" and receipt.get("exit_code") == 0,
            "objective_run did not report a successful command")
    require(before == after == expected and receipt.get("source_unchanged") is True,
            "objective_run source binding/unchanged evidence is missing")
    require(receipt.get("argv") == job["argv"], "runner argv differs from selected plan")
    require(receipt.get("log_sha256") == log["sha256"] and receipt.get("log_bytes") == log["bytes"],
            "runner raw-log binding is missing or incorrect")
    require(not receipt.get("timed_out") and not receipt.get("output_overflow") and
            receipt.get("output_reader_reaped") is True, "runner bounds/cleanup gate failed")
    if job.get("kind") == "go-test":
        counts = (receipt.get("go_events") or {}).get("counts", {})
        require(counts.get("pass", 0) > 0 and counts.get("package_pass", 0) > 0 and
                counts.get("fail", 0) == counts.get("package_fail", 0) == 0,
                "Go test completion events are absent or failing")
    outputs = []
    for relative in job.get("required_outputs", []):
        require(isinstance(relative, str), "required output must be a path string")
        path = (Path("/work") / relative).resolve()
        require(path.is_relative_to(Path("/work")), "required output escapes per-job work")
        record = file_record(path)
        require(record["bytes"] > 0, "required output is empty")
        outputs.append(record)
    return {"runner_receipt": receipt, "raw_log": log, "required_outputs": outputs}


def strict_probe_result(path, probe):
    evidence = read_json(path)
    checks = evidence.get("checks", {})
    required = tuple(probe.REQUIRED_CHECKS)
    require(len(required) == 21 and set(checks) == set(required),
            "probe did not produce exactly its 21 required checks")
    require(evidence.get("status") == "PASS" and evidence.get("exit_code") == 0 and
            evidence.get("required_checks_passed") is True and
            all(checks[name].get("status") == "PASS" for name in required),
            "strict infrastructure checks did not all pass")
    processes = evidence.get("processes", [])
    require(len(processes) == 3 and all(item.get("group_gone") is True for item in processes),
            "three application process groups were not observed and cleaned up")
    require(evidence.get("temporary_state_removed") is True, "probe temporary state was not removed")
    events = [event for event in evidence.get("events", []) if
              event.get("event") == "process_logs_persisted" and
              event.get("phase") == "before_process_cleanup"]
    require(len(events) == 3, "before-cleanup process log evidence is incomplete")
    base = Path(str(path) + ".logs").resolve()
    logs = []
    for event in events:
        streams = event.get("streams", {})
        require(set(streams) == {"stdout", "stderr"}, "process log streams are missing")
        for item in streams.values():
            relative = item.get("path")
            require(isinstance(relative, str) and not Path(relative).is_absolute() and
                    ".." not in Path(relative).parts, "unsafe process-log path")
            target = (base / relative).resolve()
            require(target.is_relative_to(base), "process log escapes exported directory")
            record = file_record(target)
            require(record["sha256"] == item.get("sha256") and record["bytes"] == item.get("bytes"),
                    "persisted process log hash/size differs")
            logs.append(record)
    return {"evidence": file_record(path), "passed": 21, "denominator": 21,
            "processes_observed": 3, "verified_process_logs": logs,
            "scope": "one host; three applications share the probe's private network namespace",
            "physical_multi_host": "NOT_ESTABLISHED"}


def worker(config_path):
    config = read_json(config_path)
    result = {"schema": 1, "status": "FAIL", "started_utc": now(),
              "command": config["kind"], "argv": config["child_argv"], "attempts": 1}
    code = 1
    runner = None
    try:
        proof = rootless_proof(config)
        write_json("/work/rootless-before.json", proof)
        print(WORKER_MARKER + json.dumps(proof, sort_keys=True), flush=True)
        runner = load_helper("/runner/objective_run.py", "objective_validate_runner")
        result["resources_before"] = runner.resources()
        if config.get("has_toolchain"):
            version_argv = ["/toolchain/bin/go", "version"]
            version = supervise(version_argv, {"seconds": 10, "output_limit": 16384,
                                "env": dict(os.environ)}, Path("/work/toolchain-version"), ())
            write_json("/work/toolchain-version/receipt.json", version)
            result["toolchain_version"] = {"supervisor": version,
                                           "trust": config["toolchain_provenance"]}
            require(version.get("exit_code") == 0 and not version.get("timed_out") and
                    not version.get("output_overflow") and version.get("pipes_reaped") and
                    version.get("namespace_launcher_reaped") and not version.get("error"),
                    "supplied Go compiler version command failed or exceeded its bounds")
        result["child_exit_code"] = subprocess.call(config["child_argv"], stdin=subprocess.DEVNULL)
        if config["kind"] == "probe":
            probe_path = Path("/work/result/infrastructure.json")
            # Preserve BLOCKED when nested user/network namespaces are unavailable.
            if result["child_exit_code"] == 3:
                require(probe_path.is_file(), "probe exited BLOCKED without evidence")
                result["probe_evidence"] = file_record(probe_path)
                blocked_probe = read_json(probe_path)
                require(blocked_probe.get("status") == "BLOCKED" and
                        blocked_probe.get("required_checks_passed") is False,
                        "probe BLOCKED exit/result mismatch")
                result["probe_blocker"] = blocked_probe.get("blocker") or blocked_probe.get("abort")
                result["probe_namespace_launch"] = blocked_probe.get("metadata", {}).get("supervisor")
                raise Blocked("infrastructure_probe: " + str(result["probe_blocker"] or
                              "required checks blocked; inspect the preserved probe evidence"))
            require(result["child_exit_code"] == 0, "infrastructure_probe failed")
            probe = load_helper("/runner/infrastructure_probe.py", "objective_validate_probe")
            result["probe"] = strict_probe_result(probe_path, probe)
        else:
            require(result["child_exit_code"] == 0, "objective_run failed")
            result.update(verified_runner_result(config))
        result["status"], code = "PASS", 0
    except Exception as error:
        result["error"] = {"type": type(error).__name__, "message": str(error)[:4000]}
        result["status"], code = ("BLOCKED", 3) if isinstance(error, Blocked) else ("FAIL", 1)
    finally:
        try:
            after = identity()
            private_identity(after, config)
            write_json("/work/rootless-after.json", after)
            if runner is not None:
                result["resources_after"] = runner.resources()
        except Exception as error:
            result["after_gate_error"] = str(error)
            result["status"], code = "FAIL", 1
        result.update(finished_utc=now(), exit_code=code)
        write_json("/work/worker.json", result)
    return code


def supervise(argv, config, destination, pass_fds):
    """Capture bounded raw bytes before cleanup and after reaping; never retry."""
    process = None
    buffers = [bytearray(), bytearray()]
    seen = [0, 0]
    hashes = [hashlib.sha256(), hashlib.sha256()]
    lock, overflow = threading.Lock(), threading.Event()
    threads, snapshots = [], {}
    started = time.monotonic()
    result = {"argv": argv, "started_utc": now(), "wall_limit_seconds": config["seconds"],
              "output_limit_bytes_per_stream": config["output_limit"], "attempts": 1}

    def drain(index, stream):
        try:
            while True:
                block = stream.read1(65536)
                if not block:
                    return
                with lock:
                    seen[index] += len(block)
                    hashes[index].update(block)
                    room = max(0, config["output_limit"] - len(buffers[index]))
                    buffers[index].extend(block[:room])
                    if len(block) > room:
                        overflow.set()
        finally:
            stream.close()

    def snapshot(phase):
        directory = destination / "logs" / phase
        directory.mkdir(parents=True)
        records = {}
        with lock:
            for index, name in enumerate(("stdout", "stderr")):
                path = directory / (name + ".log")
                path.write_bytes(bytes(buffers[index]))
                records[name] = {**file_record(path), "raw": True,
                                 "observed_bytes": seen[index],
                                 "observed_sha256": hashes[index].hexdigest(),
                                 "truncated": seen[index] > len(buffers[index])}
        snapshots[phase] = records

    try:
        process = subprocess.Popen(argv, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                   stderr=subprocess.PIPE, start_new_session=True,
                                   pass_fds=pass_fds, env=config["env"])
        result["host_launcher_pid"] = process.pid
        threads = [threading.Thread(target=drain, args=(index, stream), daemon=True)
                   for index, stream in enumerate((process.stdout, process.stderr))]
        for thread in threads:
            thread.start()
        end = started + config["seconds"]
        while process.poll() is None:
            if overflow.is_set() or time.monotonic() >= end:
                break
            time.sleep(0.025)
        result["timed_out"] = process.poll() is None and time.monotonic() >= end
        snapshot("before_process_cleanup")
    except Exception as error:
        result["error"] = {"type": type(error).__name__, "message": str(error)}
    finally:
        if "before_process_cleanup" not in snapshots:
            snapshot("before_process_cleanup")
        if process is not None:
            # Killing bubblewrap's namespace init also kills detached descendant sessions.
            for sig in (signal.SIGTERM, signal.SIGKILL):
                try:
                    os.killpg(process.pid, sig)
                except ProcessLookupError:
                    pass
                try:
                    process.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    continue
            for thread in threads:
                thread.join(timeout=2)
            result["exit_code"] = process.returncode
        else:
            result["exit_code"] = None
        snapshot("after_process_reap")
        result.update(output_overflow=overflow.is_set(),
                      namespace_launcher_reaped=process is not None and process.poll() is not None,
                      pipes_reaped=not any(thread.is_alive() for thread in threads),
                      log_snapshots=snapshots, wall_seconds=round(time.monotonic() - started, 6),
                      finished_utc=now())
        for index, (name, marker) in enumerate((("worker_proof", WORKER_MARKER),
                                               ("launcher_proof", LAUNCH_MARKER))):
            for line in bytes(buffers[index]).decode("utf-8", errors="replace").splitlines():
                if line.startswith(marker):
                    try:
                        result[name] = json.loads(line[len(marker):])
                    except ValueError:
                        pass
                    break
    return result


def choose_identity(args):
    if os.geteuid() == 0:
        import pwd
        account = pwd.getpwnam("nobody")
        uid = args.uid if args.uid is not None else account.pw_uid
        gid = args.gid if args.gid is not None else account.pw_gid
    else:
        uid = args.uid if args.uid is not None else os.getuid()
        gid = args.gid if args.gid is not None else os.getgid()
    require(uid > 0 and gid > 0, "run-as UID/GID must be nonzero")
    allowed = sorted(os.sched_getaffinity(0))
    cpus = sorted(set(int(cpu) for cpu in args.cpus.split(","))) if args.cpus else allowed[:2]
    require(1 <= len(cpus) <= 2 and set(cpus).issubset(allowed), "select one or two allowed CPUs")
    return {"uid": uid, "gid": gid, "cpus": cpus}


def selected_plan(plan, job_id, expected, deadline, output_limit):
    require(isinstance(plan, dict) and HEX.fullmatch(str(plan.get("source_manifest_sha256", ""))),
            "plan.source_manifest_sha256 is required (canonical objective_run manifest hash)")
    require(plan["source_manifest_sha256"] == expected, "plan source manifest does not match snapshot")
    require(plan.get("source_sha256", expected) == expected, "conflicting legacy source_sha256")
    jobs = plan.get("jobs")
    require(isinstance(jobs, list) and 0 < len(jobs) <= 10000, "plan.jobs must be a bounded nonempty list")
    found = [job for job in jobs if isinstance(job, dict) and job.get("id") == job_id]
    require(len(found) == 1 and JOB_ID.fullmatch(job_id), "select exactly one uniquely named safe job")
    job = dict(found[0])
    argv = job.get("argv")
    require(isinstance(argv, list) and argv and all(isinstance(item, str) and "\0" not in item
                                                 for item in argv), "argv must be a nonempty string list")
    cwd = job.get("cwd", ".")
    require(isinstance(cwd, str) and not Path(cwd).is_absolute() and ".." not in Path(cwd).parts,
            "job cwd must be relative to /source without parent traversal")
    seconds, limit = job.get("timeout_seconds", deadline), job.get("output_limit_bytes", output_limit)
    require(type(seconds) in (int, float) and 0 < seconds <= 3600, "invalid plan timeout")
    require(type(limit) is int and 1024 <= limit <= 64 * MIB, "invalid plan output bound")
    required = job.get("required_outputs", [])
    require(isinstance(required, list) and len(required) <= 128, "invalid required_outputs list")
    job.update(timeout_seconds=min(seconds, deadline), output_limit_bytes=min(limit, output_limit))
    # Only the selected job is staged. Expired legacy authorization fields are not propagated.
    return {"schema": 1, "source_manifest_sha256": expected, "source_sha256": expected, "jobs": [job]}


class Validation:
    def __init__(self, args, output, receipt):
        self.args, self.output, self.receipt = args, output, receipt
        self.source = args.source_root.resolve(strict=True)
        self.owner = choose_identity(args)
        os.sched_setaffinity(0, self.owner["cpus"])
        self.stage_context = tempfile.TemporaryDirectory(prefix="omega-objective-validate-")
        self.stage = Path(self.stage_context.name)
        self.stage.chmod(0o755)
        self.packet = self.stage / "runner"
        self.packet.mkdir(mode=0o755)
        self.inputs = {}
        helpers = {"objective_validate.py": Path(__file__).resolve(),
                   "objective_run.py": args.objective_run or self.source / "scripts/reality/objective_run.py",
                   "infrastructure_probe.py": args.infrastructure_probe or self.source / "scripts/reality/infrastructure_probe.py"}
        # resources() loads this adjacent module dynamically, including inside
        # the namespace. Keep it adjacent to the selected runner and bind its
        # exact source hash into the same provenance as the executable helpers.
        helpers["objective_probe.py"] = Path(helpers["objective_run.py"]).with_name("objective_probe.py")
        bwrap = args.bwrap or shutil.which("bwrap")
        if not bwrap:
            raise Blocked("bubblewrap unavailable; no unsafe fallback")
        helpers["bwrap"] = Path(bwrap)
        for name, original in helpers.items():
            original = original.resolve(strict=True)
            self.inputs[name] = {"path": str(original), "sha256_before": sha_file(original)}
            shutil.copyfile(original, self.packet / name)
            (self.packet / name).chmod(0o555 if name == "bwrap" else 0o444)
            require(sha_file(self.packet / name) == self.inputs[name]["sha256_before"],
                    "helper changed during staging: " + name)
        self.runner = load_helper(self.packet / "objective_run.py", "objective_validate_pure_runner")
        self.probe = load_helper(self.packet / "infrastructure_probe.py", "objective_validate_pure_probe")
        receipt.update(authorization={"basis": "current user request for fresh rootless validation on named cluster",
                                      "legacy_authorization_runner_executed": False},
                       run_as=self.owner, host_identity=identity(),
                       host_resources_before=self.runner.resources(), helpers=self.inputs,
                       pure_helpers_reused=["objective_run.manifest", "objective_run.resources",
                                            "infrastructure_probe.validate_manifest"],
                       toolchain_trust=args.toolchain_provenance, jobs=[])
        self.before = self.runner.manifest(self.source)
        write_json(output / "source-before.json", self.before)
        receipt["source_manifest_sha256"] = self.before["sha256"]
        if args.source_manifest_sha256:
            require(HEX.fullmatch(args.source_manifest_sha256) and
                    args.source_manifest_sha256 == self.before["sha256"], "supplied source manifest differs")
        # Private ancestors (notably /root) cannot be traversed by the dropped
        # identity. Pin the canonical file closure into our accessible staging
        # directory instead of widening permissions on the supplied snapshot.
        self.mounted_source = self.stage / "source"
        self.mounted_source.mkdir(mode=0o755)
        for item in self.before["files"]:
            relative = Path(item["path"])
            require(not relative.is_absolute() and ".." not in relative.parts,
                    "unsafe canonical source path")
            destination = self.mounted_source / relative
            destination.parent.mkdir(parents=True, exist_ok=True)
            if "symlink" in item:
                target = Path(item["symlink"])
                require(not target.is_absolute() and
                        (destination.parent / target).resolve().is_relative_to(self.mounted_source),
                        "source symlink escapes canonical snapshot")
                destination.symlink_to(item["symlink"])
            else:
                original = self.source / relative
                shutil.copyfile(original, destination)
                require(sha_file(destination) == item["sha256"], "source changed during staging")
                destination.chmod(0o555 if original.stat().st_mode & 0o111 else 0o444)
        staged_manifest = self.runner.manifest(self.mounted_source)
        require(staged_manifest["sha256"] == self.before["sha256"],
                "staged source differs from canonical snapshot")
        receipt["source_staging"] = {"original_path": str(self.source),
                                     "staged_path": str(self.mounted_source),
                                     "sha256": staged_manifest["sha256"],
                                     "method": "copied canonical closure; original permissions unchanged"}
        self.toolchain = args.toolchain_root.resolve(strict=True) if args.toolchain_root else None
        self.gomod = args.gomod_cache.resolve(strict=True) if args.gomod_cache else None
        if args.command in ("job", "build"):
            require(self.toolchain is not None and self.gomod is not None,
                    "--toolchain-root and --gomod-cache are required for job/build")
        if self.toolchain:
            require(self.toolchain.is_dir(), "toolchain root must be a directory")
            compiler = self.toolchain / "bin/go"
            self.inputs["go"] = {"path": str(compiler), "sha256_before": sha_file(compiler)}
            receipt["toolchain"] = {**self.inputs["go"], "root": str(self.toolchain),
                                    "version_file": text(self.toolchain / "VERSION"),
                                    "provenance": args.toolchain_provenance,
                                    "independently_verified": False}
        if self.gomod:
            require(self.gomod.is_dir(), "module cache must be a directory")
            receipt["module_cache"] = {"path": str(self.gomod), "mount": "read-only",
                                       "independently_verified": False}

    def environment(self):
        work = self.args.gowork
        if work == "auto":
            work = "/source/go.work" if (self.source / "go.work").is_file() else "off"
        elif work != "off":
            candidate = (self.source / work).resolve(strict=True)
            require(candidate.is_relative_to(self.source), "Go workspace escapes source")
            work = "/source/" + candidate.relative_to(self.source).as_posix()
        return {"PATH": "/toolchain/bin:/usr/local/bin:/usr/bin:/bin",
                "HOME": "/work/home", "TMPDIR": "/work/tmp", "LANG": "C", "LC_ALL": "C",
                "PYTHONDONTWRITEBYTECODE": "1", "GOMAXPROCS": "2", "GOFLAGS": "-mod=readonly -p=2",
                "GOTOOLCHAIN": "local", "GOENV": "off", "GOTELEMETRY": "off", "GOPROXY": "off",
                "GOSUMDB": "sum.golang.org", "GONOSUMDB": "", "GOPRIVATE": "", "GONOPROXY": "",
                "GOWORK": work, "GOMODCACHE": "/gomod", "GOCACHE": "/work/cache/go-build",
                "GOPATH": "/work/go", "GOROOT": "/toolchain", "CGO_ENABLED": "0",
                "GOOS": "linux", "GOARCH": {"x86_64": "amd64", "aarch64": "arm64"}.get(
                    platform.machine(), platform.machine()), "SOURCE_DATE_EPOCH": "0"}

    def sandbox(self, job_id, plan=None, artifacts=None, binary_manifest=None):
        require(JOB_ID.fullmatch(job_id), "unsafe job identifier")
        destination = self.output / "jobs" / job_id
        destination.mkdir(parents=True)
        work = self.stage / ("work-" + job_id)
        for relative in (".", "home", "tmp", "cache", "cache/go-build", "go", "bin", "result"):
            path = work / relative
            path.mkdir(parents=True, exist_ok=True)
            if os.geteuid() == 0:
                os.chown(path, self.owner["uid"], self.owner["gid"])
            path.chmod(0o700)
        job_packet = self.packet / job_id
        job_packet.mkdir(mode=0o755)
        if plan is not None:
            write_json(job_packet / "plan.json", plan)
            shutil.copyfile(job_packet / "plan.json", destination / "plan.json")
            child = [str(Path(sys.executable).resolve()), "/runner/objective_run.py", "job",
                     "--root", "/source", "--plan", "/runner/" + job_id + "/plan.json",
                     "--job", job_id, "--output", "/work/result"]
        else:
            require(binary_manifest is not None and artifacts is not None, "probe inputs missing")
            shutil.copyfile(binary_manifest, job_packet / "binary-manifest.json")
            child = [str(Path(sys.executable).resolve()), "/runner/infrastructure_probe.py",
                     "--nexus", "/artifacts/nexus", "--sentry", "/artifacts/sentry",
                     "--manifest", "/runner/" + job_id + "/binary-manifest.json",
                     "--source-root", "/source", "--output", "/work/result/infrastructure.json",
                     "--bwrap", self.inputs["bwrap"]["path"], "--deadline", str(self.args.probe_deadline)]
            if self.args.namespace_prerequisite_only:
                child.append("--namespace-prerequisite-only")
        config = {**self.owner, "kind": "job" if plan else "probe", "child_argv": child,
                  "source_manifest_sha256": self.before["sha256"],
                  "parent_namespaces": identity()["namespaces"],
                  "readonly_directories": ["/source", "/runner"],
                  "helper_hashes": {name: info["sha256_before"] for name, info in self.inputs.items()
                                    if name != "go"}, "has_toolchain": self.toolchain is not None,
                  "toolchain_provenance": self.args.toolchain_provenance}
        if plan:
            config["job"] = plan["jobs"][0]
        descriptors, mounts = [], []

        def bind(command, original, target, readonly=True):
            mounts.append({"source": str(original), "target": target, "readonly": readonly})
            command.extend(["--ro-bind" if readonly else "--bind", str(original), target])

        # Execute the supplied installed path: host security policy may grant
        # rootless user namespaces specifically to /usr/bin/bwrap. Executing a
        # byte-identical temporary copy loses that executable-path policy.
        # The staged copy remains available to the already isolated probe.
        require(sha_file(self.inputs["bwrap"]["path"]) == self.inputs["bwrap"]["sha256_before"],
                "bubblewrap changed before launch")
        command = [self.inputs["bwrap"]["path"], "--unshare-all", "--unshare-user",
                   "--uid", str(self.owner["uid"]), "--gid", str(self.owner["gid"]),
                   "--cap-drop", "ALL", "--die-with-parent", "--new-session", "--tmpfs", "/"]
        try:
            for directory in ("/usr", "/bin", "/sbin", "/lib", "/lib64"):
                path = Path(directory)
                if path.is_symlink():
                    command += ["--symlink", os.readlink(path), directory]
                elif path.is_dir():
                    bind(command, directory, directory)
            command += ["--dir", "/etc", "--dir", "/run", "--dir", "/sys"]
            for name, content in (("hosts", "127.0.0.1 localhost\n::1 localhost\n"),
                                  ("nsswitch.conf", "hosts: files\n")):
                path = job_packet / name
                path.write_text(content, encoding="ascii")
                path.chmod(0o444)
                bind(command, path, "/etc/" + name)
            for path in ("/etc/os-release", "/etc/ld.so.cache"):
                if Path(path).is_file():
                    bind(command, path, path)
            if Path("/sys/fs/cgroup").is_dir():
                bind(command, "/sys/fs/cgroup", "/sys/fs/cgroup")
            command += ["--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp"]
            bind(command, self.mounted_source, "/source")
            bind(command, self.packet, "/runner")
            bind(command, work, "/work", readonly=False)
            for original, target in ((self.toolchain, "/toolchain"), (self.gomod, "/gomod"),
                                     (artifacts, "/artifacts")):
                if original is not None:
                    bind(command, original, target)
                    config["readonly_directories"].append(target)
            command += ["--chdir", "/work", "--clearenv"]
            environment = self.environment()
            for key, value in environment.items():
                command += ["--setenv", key, value]
            command += [str(Path(sys.executable).resolve()), "/runner/objective_validate.py", "_worker",
                        "/runner/" + job_id + "/config.json"]
            write_json(job_packet / "config.json", config)
            for path in job_packet.iterdir():
                path.chmod(0o444)
            launch = {**self.owner, "argv": command, "seconds": self.args.deadline + 30,
                      "output_limit": self.args.output_limit_bytes,
                      "env": {"PATH": "/usr/local/bin:/usr/bin:/bin", "LANG": "C",
                              "PYTHONDONTWRITEBYTECODE": "1"}}
            launch_path = self.stage / ("launch-" + job_id + ".json")
            write_json(launch_path, launch)
            invocation = [str(Path(sys.executable).resolve()), str(Path(__file__).resolve()),
                          "_launch", str(launch_path)]
            write_json(destination / "invocation.json", {"launcher_argv": invocation,
                       "bubblewrap_argv": command, "child_argv": child,
                       "selected_argv": plan["jobs"][0]["argv"] if plan else child,
                       "environment": environment, "mounts": mounts, "worker_config": config,
                       "launch_config": launch})
            observed = supervise(invocation, launch, destination, tuple(descriptors))
        finally:
            for descriptor in descriptors:
                os.close(descriptor)
        # Keep evidence and products, not large mutable Go build caches.
        exported = destination / "work"
        exported.mkdir()
        for name in ("worker.json", "rootless-before.json", "rootless-after.json"):
            path = work / name
            if path.is_file() and not path.is_symlink():
                shutil.copyfile(path, exported / name)
        for name in ("result", "bin", "toolchain-version"):
            if (work / name).is_dir():
                self.export_tree(work / name, exported / name)
        worker_path = exported / "worker.json"
        result = {"id": job_id, "status": "FAIL", "supervisor": observed,
                  "invocation": file_record(destination / "invocation.json")}
        if worker_path.is_file():
            result["worker"] = read_json(worker_path)
        try:
            require(observed.get("namespace_launcher_reaped") and observed.get("pipes_reaped") and
                    not observed.get("timed_out") and not observed.get("output_overflow") and
                    not observed.get("error"), "supervisor bounds/cleanup failed")
            if result.get("worker", {}).get("status") == "FAIL":
                raise ValueError("sandbox worker failed: " +
                                 result["worker"].get("error", {}).get("message", "unknown failure"))
            for name in ("launcher_proof", "worker_proof"):
                if name not in observed:
                    raise Blocked("namespace/launcher unavailable; inspect raw stderr and exit code")
                private_identity(observed[name], self.owner)
            worker_result = result.get("worker")
            if worker_result is None:
                raise Blocked("sandbox did not produce worker evidence")
            if worker_result.get("status") == "BLOCKED" and observed["exit_code"] == 3:
                raise Blocked(worker_result.get("error", {}).get("message", "worker prerequisite unavailable"))
            require(worker_result.get("status") == "PASS" and worker_result.get("exit_code") ==
                    observed["exit_code"] == 0, "worker/supervisor did not both succeed")
            require((exported / "rootless-before.json").is_file() and
                    (exported / "rootless-after.json").is_file(), "rootless evidence outputs missing")
            if plan:
                raw = exported / "result" / (job_id + ".log")
                require(raw.is_file() and sha_file(raw) == worker_result["raw_log"]["sha256"],
                        "exported job raw log is missing or changed")
            result["status"] = "PASS"
        except Exception as error:
            result["status"] = "BLOCKED" if isinstance(error, Blocked) else "FAIL"
            result["error"] = {"type": type(error).__name__, "message": str(error)}
        write_json(destination / "receipt.json", result)
        self.receipt["jobs"].append(result)
        return result, exported

    def export_tree(self, source, destination):
        destination.mkdir()
        count = total = 0
        for directory, directories, files in os.walk(source, followlinks=False):
            require(not any((Path(directory) / name).is_symlink() for name in directories),
                    "linked evidence directory refused")
            for name in files:
                path = Path(directory) / name
                require(path.is_file() and not path.is_symlink(), "nonregular evidence output refused")
                count += 1
                total += path.stat().st_size
                require(count <= 1024 and total <= 512 * MIB, "exported evidence exceeds bound")
                target = destination / path.relative_to(source)
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(path, target)
                target.chmod(stat.S_IMODE(path.stat().st_mode) & 0o755)

    def run_job(self):
        original = self.args.plan.resolve(strict=True)
        pinned = self.output / "input-plan.json"
        original_hash = sha_file(original)
        shutil.copyfile(original, pinned)
        require(sha_file(pinned) == original_hash == sha_file(original), "plan changed during staging")
        plan = read_json(pinned)
        staged = selected_plan(plan, self.args.job, self.before["sha256"], self.args.deadline,
                               self.args.output_limit_bytes)
        self.receipt["input_plan"] = {**file_record(pinned), "original_path": str(original)}
        self.receipt["plan_compatibility"] = {
            "required_key": "source_manifest_sha256", "legacy_alias": "source_sha256",
            "both_equal": self.before["sha256"], "only_selected_job_staged": True}
        result, _ = self.sandbox(self.args.job, plan=staged)
        return result["status"]

    def build(self):
        artifacts = self.output / "artifacts"
        artifacts.mkdir()
        binaries = {}
        for name, cwd, package in (("nexus", self.args.nexus_cwd, self.args.nexus_package),
                                   ("sentry", self.args.sentry_cwd, self.args.sentry_package)):
            job_id = "build-" + name
            job = {"id": job_id, "cwd": cwd, "kind": "build",
                   "argv": ["/toolchain/bin/go", "build", "-trimpath", "-buildvcs=false", "-p=2",
                            "-o", "/work/bin/" + name, package],
                   "required_outputs": ["bin/" + name]}
            plan = selected_plan({"source_manifest_sha256": self.before["sha256"], "jobs": [job]},
                                 job_id, self.before["sha256"], self.args.deadline,
                                 self.args.output_limit_bytes)
            result, exported = self.sandbox(job_id, plan=plan)
            if result["status"] != "PASS":
                return result["status"]
            binary = exported / "bin" / name
            require(binary.is_file() and binary.stat().st_mode & 0o111,
                    "compiler exited zero without executable output: " + name)
            with binary.open("rb") as stream:
                header = stream.read(20)
            machine = {"x86_64": 62, "aarch64": 183}.get(platform.machine())
            require(machine is not None and len(header) == 20 and header[:6] == b"\x7fELF\x02\x01" and
                    int.from_bytes(header[18:20], "little") == machine, "host-compatible Linux ELF required")
            target = artifacts / name
            shutil.copyfile(binary, target)
            target.chmod(0o555)
            binaries[name] = {**file_record(target), "compile_job": job_id,
                              "compile_receipt_sha256": sha_file(self.output / "jobs" / job_id / "receipt.json"),
                              "argv": job["argv"], "cwd": cwd}
        full_source_files = {item["path"]: item["sha256"] for item in self.before["files"] if "sha256" in item}
        require(all(name in full_source_files for name in self.probe.REQUIRED_SOURCES),
                "snapshot lacks infrastructure probe's required source files")
        # Keep the probe's <=1 MiB manifest bounded. The complete canonical
        # snapshot remains bound by source_manifest_sha256 and source-before.json.
        source_files = {name: full_source_files[name] for name in self.probe.REQUIRED_SOURCES}
        manifest = {"schema": 1, "build_id": "objective-" + self.before["sha256"],
                    "source_manifest_sha256": self.before["sha256"],
                    "source_manifest_file_sha256": sha_file(self.output / "source-before.json"),
                    "source_files": source_files, "binaries": binaries,
                    "toolchain": self.receipt["toolchain"], "helpers": self.inputs,
                    "provenance_limit": "local reproducible build/hash binding using supplied unverified toolchain; no independent attestation"}
        manifest_path = artifacts / "binary-manifest.json"
        write_json(manifest_path, manifest)
        self.probe.validate_manifest(manifest_path, self.source,
                                     {name: str(artifacts / name) for name in binaries})
        self.receipt["binary_manifest"] = file_record(manifest_path)
        self.receipt["binaries"] = binaries
        return "PASS"

    def run_probe(self):
        manifest = self.args.manifest.resolve(strict=True)
        binaries = {name: str(getattr(self.args, name).resolve(strict=True)) for name in ("nexus", "sentry")}
        binding = self.probe.validate_manifest(manifest, self.source, binaries)
        supplied = read_json(manifest, MIB)
        require(supplied.get("source_manifest_sha256") == self.before["sha256"],
                "binary manifest must bind the full canonical source_manifest_sha256")
        artifacts = self.stage / "probe-artifacts"
        artifacts.mkdir(mode=0o755)
        for name, original in binaries.items():
            shutil.copyfile(original, artifacts / name)
            (artifacts / name).chmod(0o555)
            require(sha_file(artifacts / name) == binding["binaries"][name]["sha256"],
                    "binary changed during staging")
        shutil.copyfile(manifest, self.output / "input-binary-manifest.json")
        self.receipt["binary_binding"] = binding
        result, exported = self.sandbox("infrastructure", artifacts=artifacts, binary_manifest=manifest)
        path = exported / "result/infrastructure.json"
        if result["status"] == "PASS":
            # Verify the actual exported artifacts again in the supervising process.
            self.receipt["strict21"] = strict_probe_result(path, self.probe)
        return result["status"]

    def finish(self):
        try:
            after = self.runner.manifest(self.source)
            write_json(self.output / "source-after.json", after)
            self.receipt.update(source_manifest_sha256_after=after["sha256"],
                                source_unchanged=after["sha256"] == self.before["sha256"],
                                host_resources_after=self.runner.resources())
            require(self.receipt["source_unchanged"], "source manifest changed during validation")
            staged_after = self.runner.manifest(self.mounted_source)
            write_json(self.output / "staged-source-after.json", staged_after)
            self.receipt["source_staging"]["sha256_after"] = staged_after["sha256"]
            require(staged_after["sha256"] == self.before["sha256"],
                    "staged canonical source changed during validation")
            for name, item in self.inputs.items():
                item["sha256_after"] = sha_file(item["path"])
                require(item["sha256_before"] == item["sha256_after"], "input tool/helper changed: " + name)
        finally:
            self.stage_context.cleanup()


def parser():
    result = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = result.add_subparsers(dest="command", required=True)
    for name in ("job", "build", "probe"):
        item = commands.add_parser(name)
        item.add_argument("--source-root", required=True, type=Path)
        item.add_argument("--output", required=True, type=Path, help="fresh evidence directory outside source")
        item.add_argument("--source-manifest-sha256", help="expected canonical objective_run source manifest hash")
        item.add_argument("--toolchain-root", type=Path, help="supplied Go distribution root containing bin/go")
        item.add_argument("--gomod-cache", "--module-cache", dest="gomod_cache", type=Path)
        item.add_argument("--toolchain-provenance", default="SUPPLIED_UNVERIFIED",
                          help="recorded trust limitation, never upgraded to independent verification")
        item.add_argument("--objective-run", type=Path, help="supplied runner override, copied and hash-recorded")
        item.add_argument("--infrastructure-probe", type=Path, help="supplied probe override, copied and hash-recorded")
        item.add_argument("--bwrap", type=Path)
        item.add_argument("--uid", type=int)
        item.add_argument("--gid", type=int)
        item.add_argument("--cpus", help="one or two allowed CPU IDs, comma separated; otherwise first two")
        item.add_argument("--deadline", type=int, default=600, help="command deadline, 1..3600s; supervisor adds 30s")
        item.add_argument("--output-limit-bytes", type=int, default=16 * MIB,
                          help="each raw stream and runner log bound, 1024..67108864")
        item.add_argument("--gowork", default="auto", help="auto, off, or a workspace file within source")
        if name == "job":
            item.add_argument("--plan", required=True, type=Path)
            item.add_argument("--job", required=True)
        elif name == "build":
            item.add_argument("--nexus-cwd", default="nexus")
            item.add_argument("--nexus-package", default="./cmd/server")
            item.add_argument("--sentry-cwd", default="sentry")
            item.add_argument("--sentry-package", default="./cmd/agent")
        else:
            item.add_argument("--nexus", required=True, type=Path)
            item.add_argument("--sentry", required=True, type=Path)
            item.add_argument("--manifest", required=True, type=Path)
            item.add_argument("--probe-deadline", type=int, default=120, help="actual probe deadline, 60..180s")
            item.add_argument("--namespace-prerequisite-only", action="store_true",
                              help="only validate the namespace prerequisite; unrun strict checks remain BLOCKED")
    return result


def main(argv=None):
    argv = list(sys.argv[1:] if argv is None else argv)
    if argv and argv[0] in ("_launch", "_worker"):
        require(platform.system() == "Linux" and len(argv) == 2, "private entry point requires Linux/config")
        try:
            return launcher(argv[1]) if argv[0] == "_launch" else worker(argv[1])
        except Exception as error:
            print(json.dumps({"status": "BLOCKED", "entry": argv[0], "error": str(error)}),
                  file=sys.stderr, flush=True)
            return 3
    args = parser().parse_args(argv)
    output = args.output.resolve()
    validation = None
    receipt = {"schema": 1, "status": "FAIL", "started_utc": now(), "attempts": 1,
               "argv": [sys.executable, str(Path(__file__).resolve())] + argv,
               "command": args.command, "physical_multi_host": "NOT_ESTABLISHED"}
    try:
        if platform.system() != "Linux":
            raise Blocked("Linux required; never execute validation on the laptop")
        require(1 <= args.deadline <= 3600 and 1024 <= args.output_limit_bytes <= 64 * MIB,
                "deadline/output bound outside supported range")
        if args.command == "probe":
            require(60 <= args.probe_deadline <= 180 and args.deadline >= args.probe_deadline,
                    "probe deadline must be 60..180s and fit within --deadline")
        source = args.source_root.resolve(strict=True)
        require(source.is_dir() and not output.is_relative_to(source), "output must be outside source")
        for protected in (args.toolchain_root, args.gomod_cache):
            if protected:
                require(not output.is_relative_to(protected.resolve()), "output overlaps read-only input")
        require(not output.exists(), "output already exists; use a fresh path (no retries/overwrite)")
        output.mkdir(parents=True, mode=0o700)
        validation = Validation.__new__(Validation)
        validation.__init__(args, output, receipt)
        receipt["status"] = {"job": validation.run_job, "build": validation.build,
                             "probe": validation.run_probe}[args.command]()
    except Exception as error:
        receipt.update(status="BLOCKED" if isinstance(error, (Blocked, FileNotFoundError)) else "FAIL",
                       error={"type": type(error).__name__, "message": str(error)[:4000]})
    finally:
        if validation is not None:
            try:
                if hasattr(validation, "before"):
                    validation.finish()
                elif hasattr(validation, "stage_context"):
                    validation.stage_context.cleanup()
            except Exception as error:
                receipt.update(status="FAIL", finalization_error={"type": type(error).__name__, "message": str(error)})
        receipt.update(finished_utc=now(), exit_code={"PASS": 0, "FAIL": 1, "BLOCKED": 3}[receipt["status"]])
        # Never modify evidence belonging to an earlier invocation.
        if output.is_dir() and not (output / "receipt.json").exists() and validation is not None:
            write_json(output / "receipt.json", receipt)
    print(json.dumps({"status": receipt["status"], "exit_code": receipt["exit_code"],
                      "output": str(output), "error": receipt.get("error"),
                      "finalization_error": receipt.get("finalization_error")}))
    return receipt["exit_code"]


if __name__ == "__main__":
    sys.dont_write_bytecode = True
    sys.exit(main())
