#!/usr/bin/env python3
"""Read-only bounded probe of the authorized offload head. No credentials."""
import datetime
import hashlib
import json
import os
from pathlib import Path
import resource
import shutil
import subprocess


def read(path, limit=24000):
    try:
        data = Path(path).read_bytes()
        return data[:limit].decode(errors="replace")
    except OSError as error:
        return {"unavailable": type(error).__name__}


def main():
    result = {
        "schema": 1,
        "observed_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "scope": "authorized head process namespace, not physical capacity",
        "affinity": sorted(os.sched_getaffinity(0)),
        "logical_cpus": os.cpu_count(),
        "memory": read("/proc/meminfo", 5000),
        "membership": read("/proc/self/cgroup", 5000),
        "cgroup_mounts": [row for row in str(read("/proc/self/mountinfo")).splitlines()
                           if " - cgroup" in row],
        "limits": {name: resource.getrlimit(getattr(resource, name))
                   for name in ("RLIMIT_NPROC", "RLIMIT_NOFILE", "RLIMIT_AS")},
        "filesystem": dict(zip(("total", "used", "free"), shutil.disk_usage("/tmp"))),
        "tools": {name: shutil.which(name) for name in
                  ("go", "node", "python3", "msc", "ms-offload", "bwrap", "git")},
        "physical_independence": "UNKNOWN",
        "dedicated_cores": "UNKNOWN",
        "provider_limits": "UNKNOWN",
        "probe_sha256": hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
    }
    source = Path("/root/mscompute/rust-scheduler/src/main.rs")
    lines = str(read(source, 400000)).splitlines()
    selected = set()
    for index, line in enumerate(lines):
        if any(token in line for token in ("tasks-file", '"status"', "fn cmd_batch", "fn main(", '"batch"', "fn run_batch")):
            selected.update(range(max(0, index-3), min(len(lines), index+13)))
    result["scheduler_interface"] = [f"{i+1}: {lines[i]}" for i in sorted(selected)][:180]
    result["scheduler_binaries"] = [str(p) for p in Path("/root/mscompute/rust-scheduler/target").glob("*/msc*")][:15]
    result["existing_toolchains"] = [str(p) for root in (Path("/tmp"), Path("/usr/local"), Path("/opt"))
                                      for p in root.glob("*go*/bin/go")][:20]
    result["module_cache_candidates"] = {str(p): p.is_dir() for p in
        (Path("/tmp/omega-objective-gomod-v2"), Path("/tmp/session25-modules-20261208"),
         Path("/tmp/omega-objective-gomod"), Path.home()/"go/pkg/mod")}
    result["cgroup_root"] = {name: read("/sys/fs/cgroup/"+name, 5000) for name in
        ("cpu.max", "memory.max", "memory.current", "pids.max", "pids.current", "cpuset.cpus.effective")}
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
