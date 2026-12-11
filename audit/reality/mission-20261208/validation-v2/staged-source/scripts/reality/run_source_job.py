"""Run one read-only MSC validation job from a pre-distributed source snapshot."""
import base64
import hashlib
import json
import os
from pathlib import Path
import platform
import time
import zlib
import shlex
import subprocess
import sys

from packet_worker import FORCED_GO_ENV, receipt_binding, run_packet


def main():
    root = Path(__file__).resolve().parents[2]
    job = json.loads(base64.b64decode(sys.argv[1], validate=True))
    binding = receipt_binding(job)
    result_name = str(job["id"])
    if not result_name.replace("-", "").replace("_", "").isalnum():
        raise ValueError("unsafe evidence job id")
    try:
        on_head = Path("/root/mscompute/gradio-terminal/studios.json").is_file()
    except PermissionError:
        on_head = False
    # The head lacks the pinned cached Go toolchain. Relay only its assigned
    # job to a registered peer; source has already been copied to every peer.
    cached_go = Path.home() / ".cache/codex-go-1.26.3/go/bin/go"
    if on_head and job.get("go") and not cached_go.is_file():
        from distribute_snapshot import registered_targets
        target = next(row for row in registered_targets() if row["name"] == "node-17")
        command = shlex.join(["python3", str(Path(__file__).resolve()), sys.argv[1]])
        p = subprocess.run(["ssh", "-T", "-p", "2222", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8",
                            "ms-terminal@" + target["host"], command], capture_output=True, timeout=900)
        print(json.dumps({"event": "head_job_relay", "job": job["id"], "target": target["name"],
                          "exit_code": p.returncode, **binding}), flush=True)
        sys.stdout.buffer.write(p.stdout)
        if p.returncode:
            print(json.dumps({"event": "relay_failed", "job": job["id"], "stderr_bytes": len(p.stderr)}), flush=True)
        return p.returncode
    manifest = json.loads((root / "snapshot-manifest.json").read_text())
    files = {}
    for relative, expected in manifest["files"].items():
        data = (root / relative).read_bytes()
        if hashlib.sha256(data).hexdigest() != expected:
            raise ValueError("distributed source does not match immutable manifest")
        files[relative] = base64.b64encode(data).decode()
    os.environ.update(FORCED_GO_ENV)
    packet = dict(job, files=files)
    result = run_packet(packet, emit=False)
    if any(result.get(key) != value for key, value in binding.items()):
        raise ValueError("worker receipt binding differs from requested job")
    result["archive_sha256"] = manifest["archive_sha256"]
    evidence = root / "verification-results"
    evidence.mkdir(exist_ok=True)
    target = evidence / (result_name + "-" + str(os.getpid()) + "-" + str(time.time_ns()) + ".json.z")
    with target.open("xb") as stream:
        stream.write(zlib.compress(json.dumps(result, separators=(",", ":")).encode()))
    print(json.dumps({"event": "validation_finished", "job": job["id"], "node": platform.node(),
                      "archive_sha256": manifest["archive_sha256"], "all_expected": result["all_expected"],
                      **binding, "environment": result["environment"]}), flush=True)
    # MSC completion records are transport observations; the source-bound
    # all_expected field above is the verification verdict. Avoid auto-retrying
    # a known test failure merely because it returns a nonzero test exit code.
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
