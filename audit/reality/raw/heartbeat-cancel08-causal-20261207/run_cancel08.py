"""Focused immutable cancellation red/green; invoke only through ms-offload.

No product checkout is executed or edited. Normalization precedes sealing both
conditions. Raw receipts bind all source members, exact tool bytes and commands.
"""
import base64, hashlib, json, os, pathlib, platform, sys, tempfile, zlib
from packet_worker import run_packet, run_bounded_command, canonical_job_sha256

stage = pathlib.Path(__file__).resolve().parent
os.chdir(stage)
sha = lambda b: hashlib.sha256(b).hexdigest()
plan = json.loads((stage / "plan.json").read_text())
worker = (stage / "packet_worker.py").read_bytes()
assert sha(worker) == plan["packet_worker"]["sha256"]
blob = (stage / "source-packet.json.z").read_bytes()
assert sha(blob) == plan["source_packet"]["sha256"]
source = json.loads(zlib.decompress(blob))
files = {p: base64.b64decode(b, validate=True) for p, b in source["files"].items()}
assert {p: sha(b) for p, b in files.items()} == source["sha256"]
main = "sentry/cmd/agent/main.go"
test = plan["new_test"]["path"]
before = (stage / "heartbeat-main-before.go").read_bytes()
after = (stage / "heartbeat-main-after.go").read_bytes()
assert files[main] == before
assert sha(before) == plan["baseline_main"]["sha256"]
assert sha(after) == plan["candidate_main"]["sha256"]
assert sha(files[test]) == plan["new_test"]["sha256"]
os.environ["GOWORK"] = "off"  # Only Sentry and its explicit protocol replacement.
os.environ["GOMAXPROCS"] = "2"
os.environ["GOFLAGS"] = "-p=2"

with tempfile.TemporaryDirectory(prefix="heartbeat-cancel08-format-") as temp:
    root = pathlib.Path(temp)
    for relative in ("go.work", "scripts/audit/cluster_bootstrap.py"):
        p = root / relative
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_bytes(files[relative])
    sys.path.insert(0, str(root / "scripts/audit"))
    from cluster_bootstrap import ensure_go
    os.chdir(root)
    go = ensure_go()
    gofmt = str(pathlib.Path(go).parent / "gofmt")
    tools = {"go": {"path": go, "sha256": sha(pathlib.Path(go).read_bytes())},
             "gofmt": {"path": gofmt, "sha256": sha(pathlib.Path(gofmt).read_bytes())}}
    assert tools["go"]["sha256"] == "d68b7abbc40d0844f673f6cf06ae3cded225c50437c6454fa37ef178d079fe65"
    assert tools["gofmt"]["sha256"] == plan["format_normalization"]["pinned_gofmt_sha256"]
    fmt_test = root / "initial_heartbeat_cancel_property_test.go"
    fmt_test.write_bytes(files[test])
    fmt = run_bounded_command([gofmt, "-w", str(fmt_test)], cwd=root, env=dict(os.environ), timeout_seconds=30)
    assert fmt["exit_code"] == 0 and fmt["output_complete"]
    formatted = fmt_test.read_bytes()
    files[test] = formatted
    os.chdir(stage)

(stage / "initial_heartbeat_cancel_property_test.formatted.go").write_bytes(formatted)
normalization = {"test_path": test, "raw_sha256": plan["new_test"]["sha256"],
                 "formatted_sha256": sha(formatted), "command": fmt, "tools": tools}
(stage / "format-receipt.json").write_text(json.dumps(normalization, indent=2) + "\n")
roots = plan["required_roots"]
expression = "^(" + "|".join(roots) + ")$"
receipts = {}
for condition, main_bytes, count, expected in (("red", before, 1, 1), ("green", after, 5, 0)):
    condition_files = dict(files)
    condition_files[main] = main_bytes
    source_map = {p: sha(b) for p, b in condition_files.items()}
    argv = [go, "test", "-json", "-race", "-count=" + str(count), "-p=2",
            "-parallel=2", "-timeout=45s", "-run", expression, "./cmd/agent"]
    spec = {"argv": argv, "cwd": "sentry", "timeout_seconds": 180,
            "expected_exit": expected, "min_tests": 2,
            "forbidden_output": ["WARNING: DATA RACE", "build failed", "syntax error", "panic:"]}
    if condition == "red":
        spec["required_output"] = [r'"Action":"fail"[^\n]*"Test":"' + name + '"' for name in roots]
        spec["required_output"] += ["cancellation did not close the unpublished transport",
                                     "successful initial Write was followed by publication/startup traffic"]
    job = {"schema": 1, "id": "HEARTBEAT-CANCEL08-" + condition.upper(), "go": True,
           "scope": "Real connectLoop cancellation during private initial Write and immediately after successful Write; only two new property roots",
           "cohort_id": plan["cohort_id"], "attempt_id": condition + "-attempt01",
           "source_map_sha256": sha(json.dumps(source_map, sort_keys=True, separators=(",", ":")).encode()),
           "selected_root_tests": roots, "commands": [spec],
           "files": {p: base64.b64encode(b).decode() for p, b in condition_files.items()}}
    job["job_sha256"] = canonical_job_sha256(job)
    (stage / (condition + "-job.json")).write_text(json.dumps({k:v for k,v in job.items() if k != "files"}, indent=2) + "\n")
    receipt = run_packet(job, emit=False)
    receipt["input_source_map"] = source_map
    receipt["source_map_unchanged"] = ({r["path"]: r["sha256"] for r in receipt["source"]} == source_map
                                         == {r["path"]: r["sha256"] for r in receipt.get("final_source", [])})
    receipt["source_packet_sha256"] = sha(blob)
    receipt["tools"] = tools
    raw = json.dumps(receipt, separators=(",", ":")).encode()
    packed = zlib.compress(raw)
    (stage / (condition + "-receipt.json.z")).write_bytes(packed)
    receipts[condition] = {"sha256": sha(packed), "data": base64.b64encode(packed).decode()}
    print("CANCEL08_PROGRESS " + json.dumps({"condition": condition, "all_expected": receipt["all_expected"],
          "source_map_unchanged": receipt["source_map_unchanged"], "receipt_sha256": sha(packed)}), flush=True)

result = {"schema":1, "node": platform.node(), "cohort_id": plan["cohort_id"],
          "plan_sha256": sha((stage / "plan.json").read_bytes()), "source_packet_sha256": sha(blob),
          "driver_sha256": sha(pathlib.Path(__file__).read_bytes()), "normalization": normalization,
          "formatted_test": base64.b64encode(formatted).decode(), "receipts": receipts,
          "claim": "Retained transport and raw execution only. Independently reconcile paired named test events, source maps and exact expected compiled failures before accepting."}
result_bytes = json.dumps(result, separators=(",", ":")).encode()
(stage / "result.json.z").write_bytes(zlib.compress(result_bytes))
print("CANCEL08_RESULT_Z " + base64.b64encode(zlib.compress(result_bytes)).decode(), flush=True)
