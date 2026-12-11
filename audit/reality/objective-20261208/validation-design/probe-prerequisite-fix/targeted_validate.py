#!/usr/bin/env python3
"""One bounded head-only prerequisite check; never build or start applications."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import time


def digest(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def main():
    if sys.platform != "linux":
        raise SystemExit("Linux head required; do not execute on the laptop")
    os.sched_setaffinity(0, sorted(os.sched_getaffinity(0))[:2])
    stage, output = map(Path, sys.argv[1:])
    output.mkdir(mode=0o700)
    source = Path("/root/projects/omega-objective-20261208/source-final/repo")
    built = Path("/root/projects/omega-objective-20261208/fresh-validation/build/artifacts")
    manifest = json.loads((built / "binary-manifest.json").read_text())
    helpers = {}
    for name in ("objective_validate.py", "infrastructure_probe.py"):
        path = stage / name
        compile(path.read_bytes(), str(path), "exec")
        helpers[name] = {"path": str(path), "sha256": digest(path), "syntax": "PASS"}
    command = [sys.executable, str(stage / "objective_validate.py"), "probe",
               "--source-root", str(source),
               "--source-manifest-sha256", manifest["source_manifest_sha256"],
               "--objective-run", str(source / "scripts/reality/objective_run.py"),
               "--infrastructure-probe", str(stage / "infrastructure_probe.py"),
               "--nexus", str(built / "nexus"), "--sentry", str(built / "sentry"),
               "--manifest", str(built / "binary-manifest.json"),
               "--uid", "65534", "--gid", "65534", "--deadline", "60",
               "--probe-deadline", "60", "--output-limit-bytes", "1048576",
               "--namespace-prerequisite-only", "--output", str(output / "probe")]
    started = time.monotonic()
    completed = subprocess.run(command, stdin=subprocess.DEVNULL, capture_output=True, timeout=90,
                               env={"PATH": "/usr/local/bin:/usr/bin:/bin", "LANG": "C",
                                    "PYTHONDONTWRITEBYTECODE": "1"})
    (output / "stdout.log").write_bytes(completed.stdout)
    (output / "stderr.log").write_bytes(completed.stderr)
    receipt = {"argv": command, "exit_code": completed.returncode, "attempts": 1,
               "elapsed_seconds": time.monotonic() - started, "helpers": helpers,
               "scope": "namespace prerequisite only; no application processes or builds",
               "stdout_sha256": digest(output / "stdout.log"),
               "stderr_sha256": digest(output / "stderr.log")}
    outer = json.loads((output / "probe/receipt.json").read_text())
    probe_path = output / "probe/jobs/infrastructure/work/result/infrastructure.json"
    probe = json.loads(probe_path.read_text()) if probe_path.is_file() else {}
    worker = outer.get("jobs", [{}])[0].get("worker", {})
    supervisor = probe.get("metadata", {}).get("supervisor", {})
    receipt.update(status=outer["status"], source_unchanged=outer.get("source_unchanged"),
                   source_manifest_sha256=outer.get("source_manifest_sha256"),
                   blocker=probe.get("blocker"), error=outer.get("error"),
                   worker_error=worker.get("error"), namespace_launch=supervisor,
                   namespace_prerequisite_ready=probe.get("namespace_prerequisite_ready", False),
                   checks=probe.get("checks"), process_count=len(probe.get("processes", [])))
    if probe:
        assert len(probe["checks"]) == 21, "strict denominator changed"
        assert probe["required_checks_passed"] is False, "prerequisite check claimed full PASS"
        assert not probe.get("processes"), "prerequisite check started an application"
        assert outer.get("source_unchanged") is True, "frozen source changed"
        assert supervisor.get("argv"), "namespace argv missing"
        for stream in ("stdout", "stderr"):
            item = supervisor["raw_logs"][stream]
            path = Path(str(probe_path) + ".namespace-logs") / (stream + ".log")
            assert digest(path) == item["sha256"] and path.stat().st_size == item["bytes"], "raw launch log changed"
        assert "namespace launch rejected" in worker.get("error", {}).get("message", "") or probe.get("namespace_prerequisite_ready"), "concrete prerequisite result missing"
    (output / "targeted-receipt.json").write_text(json.dumps(receipt, indent=2) + "\n")
    print(json.dumps(receipt, indent=2))
    return 0 if probe and completed.returncode == 3 else 1


if __name__ == "__main__":
    raise SystemExit(main())
