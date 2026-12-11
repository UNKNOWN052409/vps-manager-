#!/usr/bin/env python3
"""Bounded read-only dispatch/toolchain discovery; no command retries."""
import datetime
import json
import os
from pathlib import Path
import subprocess


def contents(path, limit=18000):
    try:
        return Path(path).read_bytes()[:limit].decode(errors="replace")
    except OSError as error:
        return type(error).__name__


result = {"schema": 1, "observed_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
          "attempts": 1, "reads": {}, "candidates": []}
for path in ("/root/.local/bin/msc", "/usr/local/bin/ms-offload"):
    result["reads"][path] = contents(path)
for root in (Path("/usr/local/bin"), Path("/root/mscompute"), Path("/tmp"), Path("/opt"), Path("/root/.cache")):
    try:
        result[str(root)] = [p.name for p in root.iterdir()
                             if any(t in p.name.lower() for t in ("go", "msc", "omega", "session", "reality"))][:100]
    except OSError as error:
        result[str(root)] = type(error).__name__
for pattern in ("*/bin/go", "*/*/bin/go", "*/go*/bin/go"):
    for root in (Path("/tmp"), Path("/opt"), Path("/root/.cache")):
        result["candidates"].extend(str(p) for p in root.glob(pattern) if p.is_file())
source = contents('/root/mscompute/rust-scheduler/src/main.rs', 400000).splitlines()
result['dispatch_code'] = [f'{i+1}: {line}' for i,line in enumerate(source)
                           if any(t in line for t in ('retry', 'retries', 'timeout_secs', 'cpus_per_node'))][:80]
result['ancestor_limits'] = {}
relative = str(contents('/proc/self/cgroup', 1000)).strip().partition('::')[2]
if relative:
    candidate = Path('/sys/fs/cgroup') / relative.lstrip('/')
    boundary = Path('/sys/fs/cgroup')
    while candidate.is_relative_to(boundary):
        result['ancestor_limits'][str(candidate)] = {name: contents(candidate/name, 1500) for name in
            ('cpu.max','memory.max','memory.current','pids.max','pids.current','cpu.pressure')}
        if candidate == boundary:
            break
        candidate = candidate.parent
print(json.dumps(result, indent=2))
