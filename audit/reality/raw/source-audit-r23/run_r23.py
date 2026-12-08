#!/usr/bin/env python3
"""Run R23 isolated invariants. Expected assertion failures are counterexamples,
not product passes. Never load or edit the product workspace on an offload worker.
"""
import base64
import datetime
import hashlib
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tarfile
import tempfile
import urllib.request
import zlib

BASE = Path(__file__).resolve().parent
EXPECTED = {
 "TestR23BackupSQLModelSequentialControl": ("pass", None),
 "TestR23BackupExactlyOnceConcurrent": ("fail", "R23_BACKUP_DOUBLE_CONSUME"),
 "TestR23BackupRotationFailureAtomic": ("fail", "R23_ROTATION_PARTIAL_COMMIT"),
 "TestR23BackupStatusPropagatesDBError": ("fail", "R23_STATUS_DB_ERROR_MASKED"),
 "TestR23BackupValidationPropagatesDBError": ("fail", "R23_VALIDATION_DB_ERROR_MASKED"),
 "TestR23RatePositiveGeneratedControl": ("pass", None),
 "TestR23RateRejectsNegativeCosts": ("fail", "R23_NEGATIVE_COST_CREDITS"),
 "TestR23RateRejectsNonfiniteConfiguration": ("fail", "R23_NONFINITE_RATE"),
 "TestR23BackupSQLHasNoHiddenTransactionControl": ("pass", None),
 "TestR23CircuitReservesOneHalfOpenProbe": ("fail", "R23_UNRESERVED_PROBES"),
 "TestR23CircuitFailedProbeReopens": ("fail", "R23_FAILED_PROBE_NOT_REOPENED"),
 "TestR23CircuitSuccessfulHalfOpenProbeControl": ("pass", None),
 "TestR23ScoreFiniteInputsTraceControl": ("pass", None),
 "TestR23ScoreRejectsNaNTelemetry": ("fail", "R23_NAN_SCORE_PROPAGATION"),
 "TestR23ScoreReliabilityLowerBound": ("fail", "R23_NEGATIVE_RELIABILITY"),
 "TestR23ScoreWeightNormalization": ("fail", "R23_WEIGHT_RANGE"),
 "TestR23TopNNegativeDoesNotPanic": ("fail", "R23_NEGATIVE_TOPN_PANIC"),
 "TestR23MountLoadPropagatesFailures": ("fail", "R23_LOAD_FALSE_SUCCESS"),
 "TestR23MountDatabaseDoesNotLogCredential": ("fail", "R23_DATABASE_CREDENTIAL_LOGGED"),
 "TestR23MountDisabledDriversFailClosedControl": ("pass", None),
 "TestR23MountAuthAliasingObservation": ("pass", None),
}
receipt = {"schema_version": 1, "artifact": "source-audit-r23-offload", "recorded_at_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(), "commands": [], "fixture_integrity": [], "harness_valid": False, "product_runtime_tested": False}
raw = []


def command(argv, cwd=None, env=None, timeout=180):
    completed = subprocess.run(argv, cwd=cwd, env=env, stdout=subprocess.PIPE,
                               stderr=subprocess.STDOUT, text=True, timeout=timeout)
    receipt["commands"].append({"argv": argv, "cwd": str(cwd) if cwd else None,
                                "exit_code": completed.returncode, "output": completed.stdout})
    raw.append("COMMAND " + json.dumps(argv) + "\n" + completed.stdout)
    return completed


def go_runtime():
    existing = shutil.which("go")
    if not existing and Path("/usr/local/go/bin/go").is_file():
        existing = "/usr/local/go/bin/go"
    if existing:
        receipt["runtime_bootstrap"] = {"used_existing": True, "path": existing}
        return existing
    version = "go1.24.0"
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
    if platform.system() != "Linux" or not arch:
        raise RuntimeError("R23 bootstrap supports Linux amd64/arm64 workers")
    metadata_url = "https://go.dev/dl/?mode=json&include=all"
    with urllib.request.urlopen(metadata_url, timeout=45) as response:
        releases = json.load(response)
    release = next(item for item in releases if item["version"] == version)
    filename = version + ".linux-" + arch + ".tar.gz"
    entry = next(item for item in release["files"] if item["filename"] == filename)
    cache = Path(tempfile.mkdtemp(prefix="r23-go-"))
    archive = cache / filename
    print("R23 downloading pinned " + filename, flush=True)
    with urllib.request.urlopen("https://go.dev/dl/" + filename, timeout=90) as response, archive.open("wb") as target:
        shutil.copyfileobj(response, target)
    digest = hashlib.sha256(archive.read_bytes()).hexdigest()
    if digest != entry["sha256"]:
        raise RuntimeError("R23 Go archive official SHA256 mismatch")
    with tarfile.open(archive, "r:gz") as bundle:
        for member in bundle.getmembers():
            if member.issym() or member.islnk():
                raise RuntimeError("R23 unexpected link in Go archive")
            (cache / member.name).resolve().relative_to(cache.resolve())
        bundle.extractall(cache)
    go = str(cache / "go" / "bin" / "go")
    receipt["runtime_bootstrap"] = {"used_existing": False, "path": go,
        "version": version, "archive": filename, "sha256": digest,
        "official_metadata_url": metadata_url, "official_sha256_matched": True}
    return go


def events(text):
    result = []
    for line in text.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            continue
        if isinstance(event, dict):
            result.append(event)
    return result


try:
    manifest = json.loads((BASE / "fixture-manifest.json").read_text(encoding="utf-8"))
    for entry in manifest["files"]:
        data = (BASE / "fixture" / entry["path"]).read_bytes()
        actual = hashlib.sha256(data).hexdigest()
        if len(data) != entry["size"] or actual != entry["sha256"]:
            raise RuntimeError("fixture byte drift: " + entry["path"])
        receipt["fixture_integrity"].append(dict(entry, observed_sha256=actual))
    runner_sha = hashlib.sha256(Path(__file__).read_bytes()).hexdigest()
    if runner_sha != manifest["runner_sha256"]:
        raise RuntimeError("R23 runner byte drift")
    receipt["runner_sha256"] = runner_sha
    go = go_runtime()
    version = command([go, "version"])
    if version.returncode:
        raise RuntimeError("Go runtime does not execute")
    receipt["go_version"] = version.stdout.strip()
    env = os.environ.copy()
    env.update({"GOWORK": "off", "GOTOOLCHAIN": "local", "GOPROXY": "off", "GOMAXPROCS": "2"})
    pattern = "^(" + "|".join(EXPECTED) + ")$"
    normal = command([go, "test", "-json", "-count=1", "-timeout=45s", "-run", pattern,
                      "./internal/auth", "./internal/fleet", "./internal/scheduler", "./internal/storage"], BASE / "fixture", env)
    seen = {item["Test"]: item["Action"] for item in events(normal.stdout)
            if "Test" in item and "/" not in item["Test"] and item.get("Action") in ("pass", "fail", "skip")}
    receipt["normal_tests"] = []
    for name, (expected, marker) in EXPECTED.items():
        observed = seen.get(name)
        marker_found = marker is None or marker in normal.stdout
        receipt["normal_tests"].append({"test": name, "expected": expected,
            "observed": observed, "assertion_marker": marker, "marker_observed": marker_found})
        if observed != expected or not marker_found:
            raise RuntimeError("unexpected normal fixture outcome: " + name)
    if normal.returncode != 1 or set(seen) != set(EXPECTED):
        raise RuntimeError("normal run did not contain exactly expected assertion failures")
    gcc = shutil.which("gcc") or shutil.which("cc")
    if not gcc:
        raise RuntimeError("R23 race counterexample unexecuted: no C compiler")
    env.update({"CGO_ENABLED": "1", "CC": gcc})
    race = command([go, "test", "-race", "-json", "-count=1", "-timeout=45s",
                    "-run", "^TestR23WeightsConcurrentNoRace$", "./internal/scheduler"], BASE / "fixture", env)
    race_seen = {item["Test"]: item["Action"] for item in events(race.stdout)
                 if "Test" in item and item.get("Action") in ("pass", "fail", "skip")}
    race_ok = race.returncode == 1 and race_seen == {"TestR23WeightsConcurrentNoRace": "fail"} and "WARNING: DATA RACE" in race.stdout and "scorer.go:231" in race.stdout
    receipt["race_test"] = {"test": "TestR23WeightsConcurrentNoRace", "expected": "fail",
        "observed": race_seen.get("TestR23WeightsConcurrentNoRace"), "exit_code": race.returncode,
        "race_detector_warning": "WARNING: DATA RACE" in race.stdout,
        "unlocked_source_read_line_231_observed": "scorer.go:231" in race.stdout,
        "confirmed": race_ok, "c_compiler": gcc}
    if not race_ok:
        raise RuntimeError("race run did not prove the expected unlocked weights read")
    receipt["counts"] = {"normal_tests": len(EXPECTED), "normal_control_or_observation_passes": sum(v[0] == "pass" for v in EXPECTED.values()),
        "normal_invariant_counterexamples": sum(v[0] == "fail" for v in EXPECTED.values()),
        "race_detector_counterexamples": 1, "unexpected_outcomes": 0, "skipped": 0}
    receipt["harness_valid"] = True
except Exception as error:
    receipt["harness_error"] = type(error).__name__ + ": " + str(error)
finally:
    text = "\n\n".join(raw)
    (BASE / "raw-tests.txt").write_text(text, encoding="utf-8")
    (BASE / "offload-receipt.json").write_text(json.dumps(receipt, indent=2) + "\n", encoding="utf-8")
    packet = {"receipt": receipt, "raw_tests": text}
    encoded = base64.b64encode(zlib.compress(json.dumps(packet, separators=(",", ":")).encode("utf-8"), 9)).decode("ascii")
    print("R23_COUNTS " + json.dumps(receipt.get("counts", {})), flush=True)
    print("R23_RECEIPT_ZLIB_BASE64=" + encoded, flush=True)
    if not receipt["harness_valid"]:
        print("R23_HARNESS_ERROR " + receipt.get("harness_error", "unknown"), flush=True)
    sys.exit(0 if receipt["harness_valid"] else 1)
