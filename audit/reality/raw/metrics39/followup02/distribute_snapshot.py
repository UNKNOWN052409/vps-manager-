"""Copy a selected, hashed source snapshot to registered workers before MSC tasks.

Run on the authorized cluster head. No registry field other than name/ts_host
is retained. This transports source; MSC remains the task scheduler.
"""
import base64
from concurrent.futures import ThreadPoolExecutor, as_completed
import hashlib
import json
from pathlib import Path
import re
import shlex
import subprocess
import sys
import time
import zlib

REGISTRY = Path("/root/mscompute/gradio-terminal/studios.json")
SUFFIX = ".tail42abc9.ts.net"
INSTALL = r'''
import base64,hashlib,json,os,pathlib,platform,sys,zlib
blob=sys.stdin.buffer.read(16*1024*1024+1)
if len(blob)>16*1024*1024 or hashlib.sha256(blob).hexdigest()!=sys.argv[1]:raise ValueError('snapshot transport mismatch')
packet=json.loads(zlib.decompress(blob))
root=pathlib.Path('/tmp/omegavps-reality-'+sys.argv[1][:20])
root.mkdir(exist_ok=True)
for relative,encoded in packet['files'].items():
 target=(root/relative).resolve()
 if not target.is_relative_to(root) or target==root:raise ValueError('snapshot path escapes workspace')
 data=base64.b64decode(encoded,validate=True)
 expected=packet['sha256'][relative]
 if hashlib.sha256(data).hexdigest()!=expected:raise ValueError('snapshot content mismatch')
 target.parent.mkdir(parents=True,exist_ok=True)
 if target.exists() and target.read_bytes()!=data:raise ValueError('immutable snapshot conflict')
 if not target.exists():target.write_bytes(data)
(root/'snapshot-manifest.json').write_text(json.dumps({'archive_sha256':sys.argv[1],'files':packet['sha256']},sort_keys=True))
print(json.dumps({'node':platform.node(),'snapshot':str(root),'archive_sha256':sys.argv[1],'files':len(packet['files']),'affinity_cpus':len(os.sched_getaffinity(0))}),flush=True)
'''


def registered_targets():
    document = json.loads(REGISTRY.read_text())
    rows = document.get("studios", document) if isinstance(document, dict) else document
    entries = rows.items() if isinstance(rows, dict) else [(None, row) for row in rows]
    selected = []
    for key, row in entries:
        if not isinstance(row, dict):
            continue
        name, host = row.get("name", key), row.get("ts_host")
        if not isinstance(name, str) or not isinstance(host, str):
            continue
        host = host.removesuffix(SUFFIX)
        if not re.fullmatch(r"[A-Za-z0-9_.-]{1,80}", name) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9-]{0,62}", host):
            raise ValueError("unsafe registered target")
        selected.append({"name": name, "host": host + SUFFIX})
    if not selected or len(selected) > 256 or len({x["host"] for x in selected}) != len(selected):
        raise ValueError("empty, aliased or oversized authorized registry")
    return selected


def distribute(filename):
    blob = Path(filename).read_bytes()
    if len(blob) > 16 * 1024 * 1024:
        raise ValueError("snapshot transport bound exceeded")
    digest = hashlib.sha256(blob).hexdigest()
    command = "python3 -c " + shlex.quote(INSTALL) + " " + digest
    started = time.time()

    def install(target):
        args = ["ssh", "-T", "-p", "2222", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8",
                "ms-terminal@" + target["host"], command]
        try:
            p = subprocess.run(args, input=blob, capture_output=True, timeout=90)
            record = {"target": target["name"], "exit_code": p.returncode}
            if p.returncode == 0:
                record["receipt"] = json.loads(p.stdout)
            else:
                record["error"] = "snapshot SSH transfer failed; raw stderr withheld"
            return record
        except (subprocess.TimeoutExpired, OSError, ValueError) as error:
            return {"target": target["name"], "error_type": type(error).__name__}

    local = subprocess.run([sys.executable, "-c", INSTALL, digest], input=blob, capture_output=True, check=True)
    results = [{"target": "vps-head", "exit_code": 0, "receipt": json.loads(local.stdout)}]
    targets = registered_targets()
    with ThreadPoolExecutor(max_workers=min(20, len(targets))) as pool:
        for future in as_completed([pool.submit(install, target) for target in targets]):
            results.append(future.result())
    result = {"archive_sha256": digest, "started_unix": started, "finished_unix": time.time(),
              "registry_targets": len(targets), "results": results,
              "scope": "source transport receipts; no test, capacity or physical ownership verdict"}
    Path("snapshot-distribution.json").write_text(json.dumps(result, indent=2) + "\n")
    print(json.dumps({"distributed": sum(x.get("exit_code") == 0 for x in results),
                      "attempted": len(results), "archive_sha256": digest}), flush=True)
    return all(row.get("exit_code") == 0 for row in results)


if __name__ == "__main__":
    raise SystemExit(0 if distribute(sys.argv[1]) else 2)
