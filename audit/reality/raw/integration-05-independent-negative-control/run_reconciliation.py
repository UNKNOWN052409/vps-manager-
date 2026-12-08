"""Run the unchanged frozen reconciler and retain separate evidence diagnostics.

No component jobs are executed. Diagnostic exclusion rows are not a substitute
for the frozen reconciler's verdict, including when its input contract rejects.
"""
import ast
import base64
import hashlib
import importlib.util
import json
from pathlib import Path
import platform
import subprocess
import sys
import time
import zlib


ROOT = Path(__file__).resolve().parent
sha = lambda value: hashlib.sha256(value).hexdigest()


def read(relative):
    path = ROOT / relative
    if path.is_symlink() or path.stat().st_size > 32 * 1024 * 1024:
        raise ValueError("unsafe or oversized input: " + relative)
    return path.read_bytes()


def load(relative):
    return json.loads(read(relative))


def save(relative, value):
    data = (json.dumps(value, indent=2, allow_nan=False) + "\n").encode()
    path = OUT / relative
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("xb") as stream:
        stream.write(data)
    return {"file": relative, "bytes": len(data), "sha256": sha(data)}


started = time.time()
pins = load("input-digests.json")
for name, digest in pins.items():
    if sha(read(name)) != digest:
        raise ValueError("pinned input mismatch: " + name)

OUT = ROOT / "output"
OUT.mkdir(exist_ok=False)
source = load("inputs/source-partition1.json")
original = load("inputs/source-original22.json")
jobs = load("inputs/jobs.json")
oracle = load("inputs/format-oracle-05.json")
archive = original["archive_sha256"]
argv = [sys.executable, "scripts/reality/reconcile_source_results.py",
        "--source", "inputs/source-partition1.json", "--jobs", "inputs/jobs.json",
        "--receipts", "inputs/receipts", "--archive-sha256", archive,
        "--final-source", "inputs/format-oracle-05.json",
        "--output", str(OUT / "reconciliation.json")]
process = subprocess.run(argv, cwd=ROOT, capture_output=True, timeout=90, check=False)
(OUT / "reconcile.stdout.txt").write_bytes(process.stdout)
(OUT / "reconcile.stderr.txt").write_bytes(process.stderr)
report = json.loads((OUT / "reconciliation.json").read_bytes())

spec = importlib.util.spec_from_file_location(
    "frozen_reconciler", ROOT / "scripts/reality/reconcile_source_results.py")
frozen = importlib.util.module_from_spec(spec)
spec.loader.exec_module(frozen)
metadata = {}
records, collection_issues = frozen.load_receipts(ROOT / "inputs/receipts", archive, metadata)
prepare_error = None
try:
    frozen.prepare(source, jobs, oracle)
except (ValueError, TypeError, KeyError) as error:
    prepare_error = {"type": type(error).__name__, "message": str(error)}

job = jobs[0]
planned_key = (job["cohort_id"], job["id"], job["attempt_id"])
inventory = []
planned = []
for record in records:
    receipt = record.get("receipt", {})
    key = tuple(receipt.get(name) for name in ("cohort_id", "id", "attempt_id"))
    foreign = key[0] != job["cohort_id"]
    row = {"file": record["file"], "sha256": record.get("sha256"),
           "cohort_id": key[0], "job": key[1], "attempt_id": key[2],
           "verdict": "NOT_USED" if foreign else "NOT_ACCEPTED",
           "classification": "foreign-or-unbound" if foreign else "planned-input-rejected",
           "basis": "independent cohort exclusion inventory; not frozen reconcile output"}
    inventory.append(row)
    if key == planned_key:
        planned.append(receipt)
save("receipt-exclusion-inventory.json", {
    "schema": 1, "scope": "Independent exclusion only; no receipt acceptance",
    "frozen_cli_verdict": report["verdict"], "receipts": inventory,
    "foreign_not_used": sum(row["verdict"] == "NOT_USED" for row in inventory),
    "planned_matches": len(planned), "collection_issues": collection_issues, **metadata})
if len(planned) != 1:
    raise ValueError("expected exactly one sealed control receipt")
receipt = planned[0]
returned = {name: base64.b64decode(data, validate=True)
            for name, data in receipt["returned_files"].items()}
returned_inventory = []
for name, data in returned.items():
    pure = Path(name)
    if pure.is_absolute() or ".." in pure.parts or "\\" in name or ":" in name:
        raise ValueError("unsafe returned evidence path")
    target = OUT / "returned" / name
    target.parent.mkdir(parents=True, exist_ok=True)
    with target.open("xb") as stream:
        stream.write(data)
    returned_inventory.append({"file": "returned/" + name, "bytes": len(data), "sha256": sha(data)})

prefix = "negative-control-evidence/"
causal = json.loads(returned[prefix + "receipt.json"])
stdout = returned[prefix + "executor-preimage.stdout.jsonl"]
stderr = returned[prefix + "executor-preimage.stderr.txt"]
rows = [json.loads(line) for line in stdout.decode().splitlines() if line.strip()]
ran = sorted({row["Test"] for row in rows if row.get("Action") == "run" and row.get("Test")})
failed = sorted({row["Test"] for row in rows if row.get("Action") == "fail" and row.get("Test")})
assertions = [{"jsonl_line": index + 1, "test": row["Test"], "output": row["Output"]}
              for index, row in enumerate(rows)
              if row.get("Action") == "output" and
              ("context-capable registry was dispatched through the legacy method" in row.get("Output", "")
               or "result used legacy dispatch despite context capability" in row.get("Output", ""))]
old = returned[prefix + "old04-distributed.go.fixture"]
formatted = returned[prefix + "formatted-distributed.go.fixture"]
restored = returned["nexus/internal/executor/distributed.go"]
before_bytes = returned[prefix + "original-tracked-sha256.json"]
after_bytes = returned[prefix + "restored-tracked-sha256.json"]
before, after = json.loads(before_bytes), json.loads(after_bytes)
old_manifest = load("inputs/source04-manifest.json")
packet = json.loads(zlib.decompress(read("inputs/source-packet.json.z")))
packet_hashes = {name: sha(base64.b64decode(data, validate=True))
                 for name, data in packet["files"].items()}
tree = ast.parse(job["commands"][1]["argv"][2])
embedded = [node.value.args[0].value for node in tree.body
            if isinstance(node, ast.Assign) and any(isinstance(target, ast.Name) and target.id == "old"
                                                     for target in node.targets)]
embedded_old = base64.b64decode(embedded[0], validate=True)
task_lines = read("inputs/tasks.txt").decode().splitlines()
task_job = json.loads(base64.b64decode(task_lines[0].split()[-1], validate=True))
source_rows = {row["path"]: row["sha256"] for row in receipt["source"]}
final_rows = {row["path"]: row["sha256"] for row in receipt["final_source"]}
expected_failed = sorted(job["control_provenance"]["expected_failed_tests"])
executor_path = "nexus/internal/executor/distributed.go"
test_path = "nexus/internal/executor/context_dispatch_property_test.go"
oracle_map = oracle["final_source_sha256"]
frozen_commands = [frozen.check_command(command, receipt["commands"][index], index)
                   for index, command in enumerate(job["commands"])]
checks = {
    "partition_changes_only_task_count_and_provenance":
        {key: value for key, value in source.items() if key not in ("task_count", "independent_review_partition")} ==
        {key: value for key, value in original.items() if key != "task_count"},
    "original_task_count_22_partition_1": original["task_count"] == 22 and source["task_count"] == len(jobs) == 1,
    "canonical_job_digest_matches": frozen.canonical_digest(job) == job["job_sha256"] == receipt["job_sha256"],
    "task_payload_equals_sealed_job": task_job == job and len(task_lines) == 1,
    "all_24_receipts_indexed_without_collection_issues": len(records) == 24 and not collection_issues,
    "foreign_23_excluded": sum(row["verdict"] == "NOT_USED" for row in inventory) == 23,
    "archive_packet_matches_all_752_source_hashes": packet_hashes == original["source_sha256"] == packet["sha256"] and len(packet_hashes) == 752,
    "initial_receipt_map_matches_manifest": source_rows == original["source_sha256"],
    "final_receipt_map_matches_independent_oracle": final_rows == oracle_map,
    "tracked_752_source_hashes_match_independent_oracle": all(before.get(name) == digest for name, digest in oracle_map.items()),
    "tracked_before_after_maps_and_bytes_equal": before == after and before_bytes == after_bytes,
    "restored_bytes_equal_formatted_and_archive_executor": restored == formatted == base64.b64decode(packet["files"][executor_path], validate=True),
    "restored_digest_matches_independent_oracle": sha(restored) == oracle_map[executor_path],
    "preimage_matches_source04_manifest_and_embedded_fixture": old == embedded_old and len(old) == 11936 and sha(old) == old_manifest["source_sha256"][executor_path],
    "source04_archive_binding_matches": old_manifest["archive_sha256"] == causal["source04_archive_sha256"] == job["control_provenance"]["source04_archive_sha256"],
    "source05_archive_binding_matches": archive == causal["source05_archive_sha256"] == receipt["archive_sha256"] == job["source_archive_sha256"],
    "named_runs_and_failures_match_six_expected_names": ran == failed == expected_failed == causal["run_tests"] == causal["failed_tests"],
    "four_leaf_assertion_outputs_observed": len(assertions) == 4 and len({row["test"] for row in assertions}) == 4,
    "package_fail_observed": any(row.get("Action") == "fail" and row.get("Package") and not row.get("Test") for row in rows),
    "go_exit_1_and_no_inner_timeout": causal["go_exit_code"] == 1 and causal["problem"] is None,
    "both_frozen_command_checks_pass": all(row["verdict"] == "PASS" for row in frozen_commands),
    "captured_go_stdout_matches_command_stdout": stdout.decode() == receipt["commands"][1]["stdout"],
    "captured_DATA_RACE_marker_absent": b"DATA RACE" not in stdout + stderr + receipt["commands"][1]["stderr"].encode(),
    "captured_build_failed_marker_absent": b"[build failed]" not in stdout + stderr,
    "original05_report_remains_REJECT": load("inputs/original05-reconciliation.json")["verdict"] == "REJECT",
}
save("control-evidence-checks.json", {
    "schema": 1, "scope": "Independent inspection of retained bytes; not acceptance by frozen reconciler",
    "checks": checks, "checks_false": [key for key, value in checks.items() if not value],
    "prepare_error": prepare_error,
    "out_of_source_return_paths": [name for name in job["return_files"] if name not in original["source_sha256"]],
    "tracked_files": len(before), "extra_tracked_paths": sorted(set(before) - set(oracle_map)),
    "go_json_rows": len(rows), "run_tests": ran, "failed_tests": failed, "assertion_outputs": assertions,
    "frozen_command_checks": frozen_commands, "causal_receipt": causal,
    "test_source_sha256": packet_hashes[test_path], "returned_artifacts": returned_inventory,
    "limits": ["Six named failures comprise two parents and four assertion-failing leaf subtests.",
               "No DATA RACE text in these captured streams is not a race-freedom proof.",
               "Hash equality is retained evidence, not remote authentication or current filesystem inspection.",
               "No component jobs rerun; no physical-host, production-integration, or exactly-once claim."]})
inputs_unchanged = all(sha(read(name)) == digest for name, digest in pins.items())
execution = {
    "schema": 1, "started_unix": started, "finished_unix": time.time(), "argv": argv,
    "working_directory": str(ROOT), "reported_hostname": platform.node(), "python_version": platform.python_version(),
    "command_exit_code": process.returncode, "reconciler_verdict": report["verdict"],
    "stdout_sha256": sha(process.stdout), "stderr_sha256": sha(process.stderr), "stderr_bytes": len(process.stderr),
    "report_sha256": sha((OUT / "reconciliation.json").read_bytes()),
    "helper_sha256": sha(Path(__file__).read_bytes()), "input_digests_sha256": sha(read("input-digests.json")),
    "input_hashes_verified": len(pins), "all_pinned_inputs_unchanged": inputs_unchanged,
    "component_jobs_rerun": False, "source_archive_sha256": archive,
    "prepare_error": prepare_error,
    "foreign_not_used_in_separate_inventory": sum(row["verdict"] == "NOT_USED" for row in inventory),
    "frozen_cli_receipt_classifications": len(report.get("receipts", [])),
}
save("execution.json", execution)
print(json.dumps({"reconcile_exit_code": process.returncode, "verdict": report["verdict"],
                  "prepare_error": prepare_error, "checks_false": [key for key, value in checks.items() if not value],
                  "foreign_not_used_in_separate_inventory": sum(row["verdict"] == "NOT_USED" for row in inventory),
                  "output_directory": str(OUT)}, separators=(",", ":")))
