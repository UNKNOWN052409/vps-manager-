"""Run one immutable protocol candidate on a cluster worker."""
import hashlib
import json
from pathlib import Path
import platform
import sys
import tempfile

from cluster_run import command, ensure_go, probes

ROOT = Path(__file__).resolve().parents[2]

def main():
    go = ensure_go()
    result = probes(ROOT / "protocol", go)
    with tempfile.TemporaryDirectory(prefix="compiled-protocol-") as directory:
        artifact = Path(directory) / "protocol.test"
        build = command([go, "test", "-c", "-o", str(artifact)], ROOT / "protocol",
                        dict(__import__("os").environ, GOWORK="off"))
        result["artifact"] = {"exit_code": build["exit_code"], "output": build["output"]}
        if artifact.exists():
            result["artifact"].update(bytes=artifact.stat().st_size,
                                     sha256=hashlib.sha256(artifact.read_bytes()).hexdigest())
    result["worker"] = platform.node()
    result["id"] = sys.argv[1]
    print("AUDIT_TRIAL_RESULT_JSON " + json.dumps(result, separators=(",", ":")), flush=True)
    return int(result["artifact"]["exit_code"] != 0)

if __name__ == "__main__":
    sys.exit(main())
