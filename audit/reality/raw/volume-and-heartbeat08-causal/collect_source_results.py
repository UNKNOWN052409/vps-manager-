"""Collect source-bound validation receipts from explicitly registered peers.

This is evidence transport, not a scheduler or a test-pass decision. Failed and
duplicate attempts remain visible across all cohorts, including legacy unbound
receipts. Binding fields are transported, not authenticated or reconciled here.
Missing peer receipts remain explicit.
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
import zlib

from distribute_snapshot import registered_targets

MAX_COMPRESSED = 16 * 1024 * 1024
MAX_DECOMPRESSED = 32 * 1024 * 1024
MAX_FILES = 128
READ = r'''
import base64,json,pathlib,sys
root=pathlib.Path('/tmp/omegavps-reality-'+sys.argv[1][:20])/'verification-results'
paths=sorted(root.glob('*.json.z')) if root.is_dir() else []
if len(paths)>128:raise ValueError('too many receipt files')
rows=[]
for p in paths:
 if p.is_symlink() or p.stat().st_size>16*1024*1024:raise ValueError('unsafe receipt')
 rows.append({'name':p.name,'data':base64.b64encode(p.read_bytes()).decode()})
print(json.dumps(rows,separators=(',',':')))
'''


def decode_receipt(encoded, archive_sha256):
    data = base64.b64decode(encoded, validate=True)
    if len(data) > MAX_COMPRESSED:
        raise ValueError("compressed evidence exceeds bound")
    decoder = zlib.decompressobj()
    raw = decoder.decompress(data, MAX_DECOMPRESSED + 1)
    if len(raw) > MAX_DECOMPRESSED or not decoder.eof or decoder.unused_data:
        raise ValueError("invalid or oversized compressed evidence")
    receipt = json.loads(raw)
    if not isinstance(receipt, dict):
        raise ValueError("receipt must be an object")
    if receipt.get("archive_sha256") != archive_sha256:
        raise ValueError("receipt belongs to another source snapshot")
    return data, receipt


def collect(archive_sha256, output):
    if not re.fullmatch(r"[0-9a-f]{64}", archive_sha256):
        raise ValueError("invalid archive SHA-256")
    output = Path(output)
    output.mkdir(parents=True, exist_ok=True)
    command = "python3 -c " + shlex.quote(READ) + " " + archive_sha256

    def fetch(target):
        try:
            if target["name"] == "vps-head":
                args = [sys.executable, "-c", READ, archive_sha256]
            else:
                args = ["ssh", "-T", "-p", "2222", "-o", "BatchMode=yes",
                        "-o", "ConnectTimeout=8", "ms-terminal@" + target["host"], command]
            completed = subprocess.run(args, capture_output=True, timeout=90)
            if completed.returncode:
                return {"target": target["name"], "status": "TRANSPORT_FAILED",
                        "exit_code": completed.returncode}
            rows = json.loads(completed.stdout)
            if not isinstance(rows, list) or len(rows) > MAX_FILES:
                raise ValueError("invalid receipt list")
            receipts = []
            for row in rows:
                if not re.fullmatch(r"[A-Za-z0-9_-]+\.json\.z", row["name"]):
                    raise ValueError("unsafe receipt filename")
                data, receipt = decode_receipt(row["data"], archive_sha256)
                name = target["name"] + "--" + row["name"]
                destination = output / name
                if destination.exists() and destination.read_bytes() != data:
                    raise ValueError("immutable evidence conflict")
                if not destination.exists():
                    with destination.open("xb") as stream:
                        stream.write(data)
                receipts.append({"file": name, "sha256": hashlib.sha256(data).hexdigest(),
                                 "job": receipt.get("id"), "node": receipt.get("node"),
                                 "cohort_id": receipt.get("cohort_id"),
                                 "attempt_id": receipt.get("attempt_id"),
                                 "job_sha256": receipt.get("job_sha256"),
                                 "binding_status": receipt.get("binding_status", "legacy_unbound"),
                                 "all_expected": receipt.get("all_expected"),
                                 "commands": len(receipt.get("commands", []))})
            return {"target": target["name"], "status": "COLLECTED", "receipts": receipts}
        except (OSError, ValueError, KeyError, subprocess.TimeoutExpired) as error:
            return {"target": target["name"], "status": "COLLECTION_FAILED",
                    "error_type": type(error).__name__}

    targets = [{"name": "vps-head"}] + registered_targets()
    results = []
    with ThreadPoolExecutor(max_workers=min(20, len(targets))) as pool:
        for future in as_completed([pool.submit(fetch, target) for target in targets]):
            results.append(future.result())
    result = {"schema": 1, "archive_sha256": archive_sha256,
              "scope": "receipt collection only; missing/failed/duplicate tests are not passes",
              "targets": sorted(results, key=lambda row: row["target"])}
    (output / "collection.json").write_text(json.dumps(result, indent=2) + "\n")
    print(json.dumps({"collected": sum(len(row.get("receipts", [])) for row in results),
                      "targets": len(results), "transport_failures": sum(
                          row["status"] != "COLLECTED" for row in results)}), flush=True)
    return all(row["status"] == "COLLECTED" for row in results)


if __name__ == "__main__":
    raise SystemExit(0 if collect(sys.argv[1], sys.argv[2]) else 2)
