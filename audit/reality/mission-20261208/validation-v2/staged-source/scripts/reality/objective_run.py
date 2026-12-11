#!/usr/bin/env python3
"""Source-bound receipts for the OMEGAVPS objective; no implicit success or retries.

This runner does not claim to provide isolation. Invoke it inside the documented
unprivileged, network-isolated validation environment for untrusted code checks.
All commands are argv lists and run once. A missing prerequisite is a failure.
"""
from __future__ import annotations

import argparse
import datetime as dt
import hashlib
import importlib.util
import json
import math
import os
from pathlib import Path
import platform
import resource
import signal
import subprocess
import sys
import threading
import time


def now():
    return dt.datetime.now(dt.timezone.utc).isoformat()


def digest(data):
    return hashlib.sha256(data).hexdigest()


def write_json(path, value):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n")


def manifest(root):
    root = Path(root).resolve()
    ignored = {".git", "__pycache__", "node_modules", ".gocache", ".gotmp"}
    records = []
    for directory, directories, files in os.walk(root, followlinks=False):
        directories[:] = sorted(d for d in directories if d not in ignored)
        for name in directories[:]:
            path = Path(directory) / name
            if path.is_symlink():
                records.append({"path": path.relative_to(root).as_posix(),
                                "symlink": os.readlink(path)})
                directories.remove(name)
        for name in sorted(files):
            path = Path(directory) / name
            relative = path.relative_to(root).as_posix()
            if path.is_symlink():
                records.append({"path": relative, "symlink": os.readlink(path)})
            elif path.is_file():
                data = path.read_bytes()
                records.append({"path": relative, "bytes": len(data), "sha256": digest(data)})
    records.sort(key=lambda item: item["path"])
    encoded = json.dumps(records, sort_keys=True, separators=(",", ":")).encode()
    return {"schema": 1, "sha256": digest(encoded), "files": records,
            "file_count": len(records), "bytes": sum(r.get("bytes", 0) for r in records)}


def text_if_present(path):
    try:
        return Path(path).read_text().strip()
    except OSError:
        return None


def resources():
    cgroup = text_if_present("/proc/self/cgroup")
    mountinfo = text_if_present("/proc/self/mountinfo")
    spec = importlib.util.spec_from_file_location(
        "objective_cgroup_probe", Path(__file__).with_name("objective_probe.py"))
    probe = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(probe)
    limits = probe.visible_cgroups(cgroup, mountinfo)
    return {"schema": 1, "observed_utc": now(), "hostname": platform.node(),
            "kernel": platform.release(), "logical_cpu_count": os.cpu_count(),
            "affinity": sorted(os.sched_getaffinity(0)),
            "meminfo": text_if_present("/proc/meminfo"), "cgroup_membership": cgroup,
             "cgroup_mountinfo": "\n".join(line for line in
                 (mountinfo or "").splitlines()
                 if " - cgroup" in line),
             "cgroup_scope": "visible paths only; hidden ancestors are unknown",
            "visible_ancestor_limits": limits,
            "rlimits": {name: resource.getrlimit(getattr(resource, name)) for name in
                        ("RLIMIT_NOFILE", "RLIMIT_NPROC", "RLIMIT_AS")},
            "disk_available_bytes": os.statvfs(".").f_bavail * os.statvfs(".").f_frsize,
            "physical_host_independence": "UNKNOWN",
            "reserved_physical_capacity": "NOT_ESTABLISHED"}


def go_events(raw):
    counts = {"pass": 0, "fail": 0, "skip": 0, "package_pass": 0,
              "package_fail": 0, "package_skip": 0}
    skipped = []
    root_counts = {action: 0 for action in ("pass", "fail", "skip")}
    subtest_counts = dict(root_counts)
    for line in raw.decode(errors="replace").splitlines():
        try:
            event = json.loads(line)
        except (ValueError, TypeError):
            continue
        if not isinstance(event, dict) or event.get("Action") not in ("pass", "fail", "skip"):
            continue
        action = event["Action"]
        counts[action if event.get("Test") else "package_" + action] += 1
        if event.get("Test"):
            (subtest_counts if "/" in event["Test"] else root_counts)[action] += 1
        if action == "skip":
            skipped.append({"package": event.get("Package"), "test": event.get("Test")})
    return {"counts": counts, "root_test_counts": root_counts,
            "subtest_counts": subtest_counts, "skipped": skipped,
            "denominator": "named Go test/subtest completion events; package events reported separately"}


def run_job(args):
    plan = json.loads(args.plan.read_text())
    job = next(item for item in plan["jobs"] if item["id"] == args.job)
    argv = job["argv"]
    if not argv or not all(isinstance(value, str) for value in argv):
        raise ValueError("argv must be a nonempty string list")
    root = args.root.resolve()
    cwd = (root / job.get("cwd", ".")).resolve()
    if not cwd.is_relative_to(root):
        raise ValueError("job cwd escapes source")
    if args.output.resolve().is_relative_to(root):
        raise ValueError("evidence output must be outside the source tree")
    args.output.mkdir(parents=True, exist_ok=True)
    before = manifest(root)
    start = time.monotonic()
    usage_before = resource.getrusage(resource.RUSAGE_CHILDREN)
    receipt = {"schema": 1, "id": job["id"], "started_utc": now(),
               "argv": argv, "cwd": job.get("cwd", "."), "environment": {
                   name: os.environ.get(name) for name in
                   ("GOTOOLCHAIN", "GOMAXPROCS", "GOWORK", "GOFLAGS", "CGO_ENABLED",
                    "GOPROXY", "GOMODCACHE", "GOCACHE")},
               "source_sha256_before": before["sha256"],
               "source_sha256_expected": plan.get("source_sha256"),
               "source_file_count": before["file_count"],
               "resource_observation": resources(), "uid": os.getuid(),
               "attempts": 1, "timeout_seconds": job.get("timeout_seconds", 600)}
    log_path = args.output / (job["id"] + ".log")
    timeout = receipt["timeout_seconds"]
    limit = job.get("output_limit_bytes", 16 * 1024 * 1024)
    if not isinstance(timeout, (int, float)) or not math.isfinite(timeout) or not 0 < timeout <= 3600:
        raise ValueError("timeout must be greater than zero and at most 3600s")
    if not isinstance(limit, int) or not 1024 <= limit <= 64 * 1024 * 1024:
        raise ValueError("output limit must be 1KiB to 64MiB")
    process = None
    overflow = threading.Event()
    reader = None
    try:
        if plan.get("source_sha256") and plan["source_sha256"] != before["sha256"]:
            raise ValueError("source manifest does not match the registered plan")
        with log_path.open("wb") as log:
            process = subprocess.Popen(argv, cwd=cwd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                       stdin=subprocess.DEVNULL, start_new_session=True)
            def drain():
                kept = 0
                while True:
                    data = process.stdout.read(65536)
                    if not data:
                        break
                    room = max(0, limit - kept)
                    log.write(data[:room])
                    kept += min(room, len(data))
                    if len(data) > room:
                        overflow.set()
                        try:
                            os.killpg(process.pid, signal.SIGKILL)
                        except ProcessLookupError:
                            pass
            reader = threading.Thread(target=drain, daemon=True)
            reader.start()
            try:
                receipt["exit_code"] = process.wait(timeout=timeout)
            except subprocess.TimeoutExpired:
                receipt["timed_out"] = True
                os.killpg(process.pid, signal.SIGTERM)
                try:
                    process.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    os.killpg(process.pid, signal.SIGKILL)
                    process.wait(timeout=3)
                receipt["exit_code"] = process.returncode
            finally:
                # Reap descendants in the command's process group even when its
                # leader exited successfully but left inherited output pipes.
                try:
                    os.killpg(process.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                reader.join(timeout=3)
                receipt["output_reader_reaped"] = not reader.is_alive()
    except (OSError, ValueError) as error:
        receipt.update(exit_code=None, error=str(error))
    receipt["wall_seconds"] = round(time.monotonic() - start, 6)
    usage_after = resource.getrusage(resource.RUSAGE_CHILDREN)
    receipt["child_usage"] = {
        "user_cpu_seconds": usage_after.ru_utime - usage_before.ru_utime,
        "system_cpu_seconds": usage_after.ru_stime - usage_before.ru_stime,
        "max_rss_kib": usage_after.ru_maxrss,
        "max_rss_scope": "process-wide cumulative child high-water mark; not a per-job delta"}
    receipt["finished_utc"] = now()
    after = manifest(root)
    receipt["source_sha256_after"] = after["sha256"]
    receipt["source_unchanged"] = before["sha256"] == after["sha256"]
    data = log_path.read_bytes() if log_path.exists() else b""
    receipt.update(log_bytes=len(data), log_sha256=digest(data),
                   output_limit_bytes=limit, output_overflow=overflow.is_set(),
                   go_events=go_events(data) if job.get("kind") == "go-test" else None)
    receipt["status"] = "PASS" if (receipt.get("exit_code") == 0 and
        receipt["source_unchanged"] and not receipt.get("timed_out") and
        not overflow.is_set() and receipt.get("output_reader_reaped")) else "FAIL"
    write_json(args.output / (job["id"] + ".json"), receipt)
    print(json.dumps({k: receipt[k] for k in ("id", "status", "exit_code", "wall_seconds",
                                           "source_unchanged", "log_sha256")}))
    return int(receipt["status"] != "PASS")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    for command in ("manifest", "resources"):
        item = sub.add_parser(command)
        item.add_argument("--root", type=Path, default=Path("."))
        item.add_argument("--output", required=True, type=Path)
    item = sub.add_parser("job")
    item.add_argument("--root", required=True, type=Path)
    item.add_argument("--plan", required=True, type=Path)
    item.add_argument("--job", required=True)
    item.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    if args.command == "job":
        return run_job(args)
    write_json(args.output, manifest(args.root) if args.command == "manifest" else resources())
    return 0


if __name__ == "__main__":
    sys.exit(main())
