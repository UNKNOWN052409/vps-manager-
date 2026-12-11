"""Read-only, stdlib-only evidence reconciliation. Never imports project code."""
import collections
import hashlib
import itertools
import json
import math
from pathlib import Path
import re
import statistics
import sys

ROOT = Path(sys.argv[1] if len(sys.argv) > 1 else "/root/projects/omega-objective-20261208/evidence")
SOURCE = Path("/root/projects/omega-objective-20261208/source-interim/repo")
FILES = ["architecture-plan.json", "architecture-summary.json", "architecture-events.jsonl",
         "architecture-stress-summary.json", "architecture-stress-events.jsonl"]
report = {"schema_version": 3, "mode": "independent-read-only-offloaded-verification",
          "root": str(ROOT), "inputs": [], "checks": [], "errors": []}
docs = {}

def check(name, ok, details=None):
    report["checks"].append({"name": name, "status": "unknown" if ok is None else "pass" if ok else "fail", "details": details})

def walk(obj, path="$"):
    yield path, obj
    if isinstance(obj, dict):
        for key, value in obj.items():
            yield from walk(value, path + "." + key)
    elif isinstance(obj, list):
        for index, value in enumerate(obj):
            yield from walk(value, path + "[" + str(index) + "]")

def direct(obj, keys):
    if isinstance(obj, dict):
        for key in keys:
            if key in obj:
                return obj[key]
    return None

def field(obj, *keys):
    found = direct(obj, keys)
    if found is not None:
        return found
    values = [value for path, node in walk(obj) if isinstance(node, dict)
              for key, value in node.items() if key in keys]
    return values[0] if values and all(v == values[0] for v in values) else None

def compact(obj, depth=0):
    if depth > 6:
        return {"type": type(obj).__name__}
    if isinstance(obj, dict):
        return {k: compact(v, depth + 1) for k, v in obj.items()}
    if isinstance(obj, list):
        if len(obj) > 16:
            return {"length": len(obj), "first": compact(obj[0], depth + 1) if obj else None}
        return [compact(v, depth + 1) for v in obj]
    if isinstance(obj, str) and len(obj) > 600:
        return obj[:600] + "...[truncated]"
    return obj

def stat_key(path):
    s = path.stat()
    return (s.st_size, s.st_mtime_ns)

event_reports = {}
for name in FILES:
    path = ROOT / name
    try:
        before = stat_key(path)
        digest = hashlib.sha256()
        if name.endswith(".jsonl"):
            kinds = collections.Counter()
            structures = {}
            result_groups = {}
            numeric = collections.defaultdict(collections.Counter)
            run_ids = collections.Counter()
            parse_errors = []
            lines = 0
            with path.open("rb") as handle:
                for line_number, raw in enumerate(handle, 1):
                    digest.update(raw)
                    if not raw.strip():
                        continue
                    lines += 1
                    try:
                        event = json.loads(raw)
                    except Exception as exc:
                        parse_errors.append({"line": line_number, "error": str(exc)[:180]})
                        continue
                    kind = direct(event, ("event", "type", "kind", "event_type"))
                    if not isinstance(kind, (str, int)):
                        kind = "[no scalar event kind]"
                    kind = str(kind)
                    kinds[kind] += 1
                    structures.setdefault(kind, compact(event))
                    rid = field(event, "run_id", "sample_id")
                    if isinstance(rid, str):
                        run_ids[rid] += 1
                    for loc, node in walk(event):
                        if not isinstance(node, dict):
                            continue
                        tid = direct(node, ("task_id",))
                        if tid is not None:
                            signature = kind + " @ " + re.sub(r"\[\d+\]", "[]", loc)
                            group = result_groups.setdefault(signature, {"rows": 0, "pairs": set(), "per_run": collections.Counter(), "keys": set(), "boolean_fields": collections.defaultdict(collections.Counter)})
                            group["rows"] += 1
                            group["pairs"].add((str(rid), str(tid)))
                            group["per_run"][str(rid)] += 1
                            group["keys"].update(node)
                            for key, value in node.items():
                                if isinstance(value, bool):
                                    group["boolean_fields"][key][str(value)] += 1
                        for key, value in node.items():
                            if isinstance(value, (int, float)) and not isinstance(value, bool) and re.search(r"(count|completed|mismatch|tasks|result)", key):
                                numeric[kind + "." + key][str(value)] += 1
            result_summary = {}
            for key, group in result_groups.items():
                result_summary[key] = {"rows": group["rows"], "unique_run_task_pairs": len(group["pairs"]),
                    "per_run": dict(group["per_run"]), "keys": sorted(group["keys"]),
                    "boolean_fields": {k: dict(v) for k, v in group["boolean_fields"].items()}}
            event_reports[name] = {"nonblank_lines": lines, "parse_errors": parse_errors,
                "event_kinds": dict(kinds), "task_id_groups": result_summary, "run_event_counts": dict(run_ids),
                "numeric_field_distributions": {k: dict(v) for k, v in numeric.items()},
                "event_examples": structures}
            check(name + ": JSONL parses", not parse_errors, {"records": lines})
        else:
            raw = path.read_bytes()
            digest.update(raw)
            docs[name] = json.loads(raw)
        after = stat_key(path)
        report["inputs"].append({"name": name, "path": str(path), "bytes": before[0], "sha256": digest.hexdigest(), "stable_during_read": before == after})
        check(name + ": stable during read", before == after)
    except Exception as exc:
        report["errors"].append({"file": name, "error": str(exc)})

report["event_analysis"] = event_reports
plan = docs.get("architecture-plan.json", {})
summary = docs.get("architecture-summary.json", {})
stress = docs.get("architecture-stress-summary.json", {})
report["plan"] = compact(plan)
report["summary_top_level"] = {k: compact(v) for k, v in summary.items() if not isinstance(v, list)}
report["stress"] = compact(stress)

registration_path = SOURCE / "audit/reality/experiments.json"
script_path = SOURCE / "scripts/reality/architecture_experiment.py"
binding_inputs = {}
for label, path in (("registration", registration_path), ("interim_architecture_script", script_path)):
    try:
        raw = path.read_bytes()
        binding_inputs[label] = {"path": str(path), "bytes": len(raw), "sha256": hashlib.sha256(raw).hexdigest()}
        if label == "registration":
            report["registration"] = json.loads(raw)
    except Exception as exc:
        report["errors"].append({"file": str(path), "error": str(exc)})
report["binding_inputs"] = binding_inputs

def hashes(obj):
    return {path: value for path, value in walk(obj) if isinstance(value, str) and re.fullmatch(r"[0-9a-fA-F]{64}", value)}

report["plan_hash_bindings"] = hashes(plan)
report["summary_hash_bindings"] = {p: v for p, v in hashes(summary).items() if "[" not in p}
canonical = lambda value: hashlib.sha256(json.dumps(value, sort_keys=True, separators=(",", ":")).encode()).hexdigest()
report["plan_digest_candidates"] = {"canonical_all_fields": canonical(plan), "canonical_without_plan_sha256": canonical({k: v for k, v in plan.items() if k != "plan_sha256"})}
for name, source_key in (("registration_sha256", "registration"), ("source_sha256", "interim_architecture_script")):
    claimed = direct(plan, (name,))
    actual = binding_inputs.get(source_key, {}).get("sha256")
    check("plan " + name + " matches examined bytes", None if claimed is None or actual is None else claimed == actual, {"claimed": claimed, "actual": actual})
    summary_claim = direct(summary, (name,))
    check("summary " + name + " matches plan", None if claimed is None or summary_claim is None else claimed == summary_claim, {"plan": claimed, "summary": summary_claim})

def condition(row):
    v = direct(row, ("condition", "condition_id", "architecture"))
    return direct(v, ("id", "name")) if isinstance(v, dict) else v

def workload(row):
    v = direct(row, ("workload", "workload_id"))
    return direct(v, ("id", "name")) if isinstance(v, dict) else v

def sample_lists(obj):
    found = []
    for path, node in walk(obj):
        if isinstance(node, list) and node and all(isinstance(r, dict) for r in node):
            score = sum(condition(r) in ("H1", "H2", "H3") and workload(r) is not None for r in node)
            if score:
                found.append((score, path, node))
    return sorted(found, key=lambda v: -v[0])

run_candidates = sample_lists(summary)
plan_candidates = sample_lists(plan)
report["sample_list_candidates"] = {"summary": [{"path": p, "length": len(a), "recognized": s} for s, p, a in run_candidates], "plan": [{"path": p, "length": len(a), "recognized": s} for s, p, a in plan_candidates]}
records = run_candidates[0][2] if run_candidates else []
planned = plan_candidates[0][2] if plan_candidates else []
report["record_fields"] = sorted({k for r in records for k in r})
report["first_record"] = compact(records[0]) if records else None

def label(row):
    return (condition(row), workload(row), direct(row, ("replicate", "replicate_id", "rep")))

labels = [label(r) for r in records]
planned_labels = [label(r) for r in planned]
by_condition = collections.Counter(condition(r) for r in records)
by_workload = collections.Counter(workload(r) for r in records)
replicates = sorted({str(label(r)[2]) for r in records})
check("27 distinct condition/workload/replicate samples", len(records) == 27 and len(set(labels)) == 27, {"records": len(records), "unique_labels": len(set(labels))})
check("3x3x3 Cartesian sample coverage", len(set(labels)) == 27 and set(by_condition) == {"H1", "H2", "H3"} and len(by_workload) == 3 and len(replicates) == 3)
check("summary labels match plan order", None if not planned else labels == planned_labels)
run_ids = [direct(r, ("run_id", "sample_id")) for r in records]
check("sample run IDs present and unique", bool(records) and all(run_ids) and len(set(run_ids)) == len(records))

rows = []
for record in records:
    rows.append({"condition": condition(record), "workload": workload(record), "replicate": label(record)[2],
        "run_id": direct(record, ("run_id", "sample_id")),
        "expected": field(record, "task_count", "expected_tasks", "tasks_expected", "expected_task_count", "tasks_total"),
        "completed": field(record, "completed_tasks", "tasks_completed", "verified_tasks", "completed_task_count", "verified_result_count", "output_count"),
        "mismatches": field(record, "mismatch_count", "mismatches", "incorrect_results"),
        "cleanup": field(record, "cleanup_confirmed"),
        "eligible": field(record, "eligible"),
        "rate": field(record, "verified_tasks_per_second"),
        "source_sha256": field(record, "source_sha256"), "registration_sha256": field(record, "registration_sha256"), "plan_sha256": field(record, "plan_sha256")})
report["observed_samples"] = rows
report["denominators"] = {"samples": len(records), "by_condition": dict(by_condition), "by_workload": dict(by_workload), "replicates": replicates,
    "completed_sum": sum(r["completed"] for r in rows) if rows and all(isinstance(r["completed"], int) for r in rows) else None,
    "cleanup_true": sum(r["cleanup"] is True for r in rows), "eligible_true": sum(r["eligible"] is True for r in rows),
    "mismatch_zero": sum(r["mismatches"] == 0 for r in rows)}
for name in ("source_sha256", "registration_sha256", "plan_sha256"):
    claimed = direct(plan, (name,))
    if claimed is None and name == "plan_sha256":
        claimed = direct(summary, (name,))
    values = [r[name] for r in rows]
    check("every sample " + name + " binding", None if not claimed or any(v is None for v in values) else all(v == claimed for v in values), {"claimed": claimed, "distinct_nonnull": sorted({v for v in values if v is not None})})
check("all sample cleanup confirmed", None if not rows or any(r["cleanup"] is None for r in rows) else all(r["cleanup"] is True for r in rows))
check("all sample mismatches zero", None if not rows or any(r["mismatches"] is None for r in rows) else all(r["mismatches"] == 0 for r in rows))
check("all sample task denominators complete", None if not rows or any(not isinstance(r["expected"], int) or not isinstance(r["completed"], int) for r in rows) else all(r["expected"] == r["completed"] for r in rows))

medians = {}
for c in ("H1", "H2", "H3"):
    medians[c] = {}
    for w in sorted(by_workload):
        rates = [r["rate"] for r in rows if r["condition"] == c and r["workload"] == w]
        if len(rates) == 3 and all(isinstance(v, (int, float)) and math.isfinite(v) and v > 0 for v in rates):
            medians[c][w] = statistics.median(rates)
ratios = {c: {w: medians[c][w] / medians["H1"][w] for w in medians[c] if w in medians["H1"]} for c in ("H2", "H3")}
eligible_complete = bool(rows) and len(rows) == 27 and all(r["cleanup"] is True and r["mismatches"] == 0 and isinstance(r["completed"], int) and r["completed"] == r["expected"] for r in rows)
qualified = [c for c, values in ratios.items() if len(values) == 3 and sum(v >= 1.15 for v in values.values()) >= 2 and min(values.values()) >= .9]
preferred = qualified[0] if len(qualified) == 1 else "H1" if not qualified else None
selection = direct(summary, ("selection", "decision", "comparison"))
report["independent_selection"] = {"rule": "candidate medians/H1 >=1.15 on at least two workloads and >=0.9 on all; both qualify gives null, subject to correctness/cleanup eligibility", "medians": medians, "ratios": ratios, "performance_qualified": qualified, "preferred_if_all_records_eligible": preferred, "all_records_eligibility_established": eligible_complete, "recorded_selection": selection}
if isinstance(selection, dict):
    recorded_qualified = direct(selection, ("qualified", "qualified_conditions"))
    recorded_preferred = direct(selection, ("preferred", "winner", "preferred_condition"))
    check("selection qualification independently agrees", None if not eligible_complete or not isinstance(recorded_qualified, list) else sorted(recorded_qualified) == qualified)
    check("selection preferred independently agrees", None if not eligible_complete else recorded_preferred == preferred)
else:
    check("selection result accessible", None)

stress_candidates = []
for path, node in walk(stress):
    if isinstance(node, list) and node and all(isinstance(v, dict) for v in node):
        score = sum(any(k in v for k in ("checks", "passed", "case", "case_id", "fault", "name")) for v in node)
        if score:
            stress_candidates.append((score, path, node))
stress_candidates.sort(key=lambda v: -v[0])
cases = stress_candidates[0][2] if stress_candidates else []
case_rows = []
for case in cases:
    checks = direct(case, ("checks",))
    flags = {p: value for p, value in walk(checks) if isinstance(value, bool)} if checks is not None else {}
    case_rows.append({"name": direct(case, ("name", "case", "case_id", "fault", "id")), "passed": direct(case, ("passed", "pass", "ok")), "check_count": len(flags), "failed_checks": [p for p, value in flags.items() if not value], "details": compact(case)})
report["stress_case_analysis"] = {"path": stress_candidates[0][1] if stress_candidates else None, "count": len(cases), "cases": case_rows}
check("14 stress cases represented", len(cases) == 14)
check("all explicit stress checks pass", None if not case_rows or any(not r["check_count"] for r in case_rows) else all(not r["failed_checks"] for r in case_rows))
report["source_review"] = {"objective_run.py": "PENDING_FINAL_FREEZE_NOT_INSPECTED", "objective_probe.py": "PENDING_FINAL_FREEZE_NOT_INSPECTED", "preflight21_and_gomod": "USER_REPORTED_NOT_VERIFIED_BY_THIS_BUNDLE", "physical_host_independence": "UNKNOWN", "bwrap": "USER_REPORT_HEAD_ONLY; not tested here"}
report["status_counts"] = dict(collections.Counter(c["status"] for c in report["checks"]))
report["limitations"] = ["Receipts are not independent instrumentation of elapsed time or physical hosts.", "No project code imported/executed, no benchmark rerun, no objective scripts read before final freeze.", "Generic schema extraction fails closed to unknown; raw examples permit review without treating missing fields as success.", "The remote bundle is hashed; local/remote equality requires matching local hashes or a transfer manifest."]
print(json.dumps(report, sort_keys=True, separators=(",", ":"), allow_nan=False))
