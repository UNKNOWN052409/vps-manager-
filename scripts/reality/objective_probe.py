#!/usr/bin/env python3
"""Permission-tolerant, read-only cluster preflight. No nominal-core summation."""
import datetime
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import resource
import shutil
import subprocess


def read(path):
    try:
        return Path(path).read_text().strip()
    except OSError:
        return None


def observe_file(path):
    try:
        value = Path(path)
        if not value.is_file():
            return {"path": str(value), "status": "ABSENT"}
        data = value.read_bytes()
        return {"path": str(value), "status": "READABLE", "bytes": len(data),
                "sha256": hashlib.sha256(data).hexdigest()}
    except OSError as error:
        return {"path": str(path), "status": "UNAVAILABLE", "error": type(error).__name__}


def visible_cgroups(membership, mountinfo, reader=read):
    """Map membership through mount roots for both cgroup versions.

    A container can expose only its own cgroup subtree. Missing or hidden
    ancestors stay unknown even when every visible value says unlimited.
    """
    def unescape(value):
        return re.sub(r"\\([0-7]{3})", lambda match: chr(int(match[1], 8)), value)

    mounts = []
    for line in (mountinfo or "").splitlines():
        left, separator, right = line.partition(" - ")
        fields, kind = left.split(), right.split()
        if not separator or len(fields) < 6 or len(kind) < 3 or kind[0] not in ("cgroup", "cgroup2"):
            continue
        mounts.append((kind[0], Path(unescape(fields[3])),
                       Path(unescape(fields[4])), set(kind[2].split(","))))
    limits = []
    for line in (membership or "").splitlines():
        fields = line.split(":", 2)
        if len(fields) != 3:
            continue
        _, controllers, member = fields
        version = 2 if not controllers else 1
        for kind, root, mount, options in mounts:
            if (version == 2) != (kind == "cgroup2"):
                continue
            if version == 1 and not set(controllers.split(",")).intersection(options):
                continue
            try:
                relative = Path(member).relative_to(root)
                mapping = "membership_relative_to_mount_root"
            except ValueError:
                if member != "/":
                    limits.append({"version": version, "controllers": controllers,
                                   "mount": str(mount), "mount_root": str(root),
                                   "membership": member, "mapping": "UNKNOWN"})
                    continue
                relative = Path(".")
                mapping = "namespace_root_at_visible_mount"
            keys = (("cpu.max", "cpu.stat", "cpuset.cpus.effective", "memory.max",
                     "memory.current", "memory.swap.max", "pids.max", "pids.current")
                    if version == 2 else
                    ("cpu.cfs_quota_us", "cpu.cfs_period_us", "cpu.stat", "cpuset.cpus",
                     "cpuset.effective_cpus", "memory.limit_in_bytes", "memory.usage_in_bytes",
                     "memory.memsw.limit_in_bytes", "pids.max", "pids.current"))
            current = mount / relative
            while current.is_relative_to(mount):
                values = {key: reader(current / key) for key in keys}
                limits.append({"version": version, "controllers": controllers,
                               "path": str(current), "mount": str(mount),
                               "mount_root": str(root), "membership": member,
                               "mapping": mapping, **values})
                if current == mount:
                    break
                current = current.parent
    return limits


def probe():
    membership = read("/proc/self/cgroup")
    mountinfo = read("/proc/self/mountinfo")
    limits = visible_cgroups(membership, mountinfo)
    version_files = [Path("/tmp/fabric-audit-tools/go/VERSION"),
                     Path("/usr/local/go/VERSION"), Path.home() / "go/VERSION"]
    caches = ["/root/projects/omega-objective-20261208/gomod", "/root/go/pkg/mod",
              str(Path.home() / "go/pkg/mod"), "/tmp/fabric-audit-tools/gomod",
              "/tmp/fabric-audit-tools/gomodcache", "/tmp/session25-modules-20261208"]
    cache_rows = []
    for candidate in caches:
        row = {"path": candidate}
        try:
            path = Path(candidate)
            row["exists"] = path.is_dir()
            if row["exists"]:
                row["sqlite"] = [observe_file(path / item) for item in
                    ("modernc.org/sqlite@v1.36.1/go.mod", "modernc.org/libc@v1.61.13/go.mod")]
        except OSError as error:
            row.update(exists=None, error=type(error).__name__)
        cache_rows.append(row)
    tools = {name: shutil.which(name) for name in ("go", "gcc", "bwrap", "node", "git", "python3")}
    isolation = {"status": "UNAVAILABLE", "reason": "bwrap absent"}
    if tools["bwrap"]:
        argv = [tools["bwrap"], "--unshare-user", "--unshare-net", "--ro-bind", "/", "/",
                "--", "/usr/bin/true"]
        try:
            result = subprocess.run(argv, capture_output=True, timeout=5)
            isolation = {"status": "AVAILABLE" if result.returncode == 0 else "UNAVAILABLE",
                         "exit_code": result.returncode,
                         "stderr": result.stderr.decode(errors="replace")[:2048]}
        except (OSError, subprocess.TimeoutExpired) as error:
            isolation = {"status": "UNAVAILABLE", "reason": str(error)}
    return {"schema": 1, "observed_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
            "hostname": platform.node(), "uid": os.getuid(), "kernel": platform.release(),
            "logical_cpus": os.cpu_count(), "affinity": sorted(os.sched_getaffinity(0)),
            "meminfo": read("/proc/meminfo"), "cgroup_membership": membership,
            "cgroup_mountinfo": "\n".join(line for line in
                (mountinfo or "").splitlines() if " - cgroup" in line),
            "visible_limits": limits, "hidden_ancestor_limits": "UNKNOWN",
            "process_limits": {name: resource.getrlimit(getattr(resource, name)) for name in
                               ("RLIMIT_NPROC", "RLIMIT_NOFILE", "RLIMIT_AS")},
            "tools": tools, "user_network_namespace": isolation,
            "toolchain_versions": [observe_file(path) for path in version_files],
            "module_caches": cache_rows,
            "machine_id_sha256": hashlib.sha256((read('/etc/machine-id') or '').encode()).hexdigest(),
            "physical_host_independence": "UNKNOWN", "reserved_physical_capacity": "NOT_ESTABLISHED"}


if __name__ == "__main__":
    print(json.dumps(probe(), sort_keys=True))
