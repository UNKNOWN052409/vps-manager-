"""Offline independent reconciliation of durable source receipts; never executes jobs.

CLI: --source integration-source-03.json --jobs integration-jobs-03.json
     --receipts collected-directory [--final-source reviewed-final-hashes.json]
     [--archive-sha256 HEX] [--output reconciliation.json]

The optional final manifest is {archive_sha256, final_source_sha256: {path: hash}}.
It must cover the entire source map. Changes are allowed only for format_paths,
and apply only to jobs that explicitly run gofmt -w on those paths. Without it,
final hashes must equal the input source. Pin this oracle independently; copying
unreviewed receipt hashes into it is not independent validation.

All receipts remain in the report. One planned attempt requires exactly one raw
receipt: retries need distinct, explicitly planned attempt IDs, and every planned
attempt must meet its own expectations. Foreign cohorts cannot fill missing jobs.
The receipt directory must include collection.json; every indexed file/hash and
transport status is checked. Raw files omitted from that index also reject.
Logs and hashes are evidence assertions, not authentication, physical-host proof,
suite-membership proof, or an exactly-once execution guarantee.
"""
import argparse
import base64
import hashlib
import json
import math
from pathlib import Path, PurePosixPath
import re
import sys
import zlib

MAX_COMPRESSED = 16 * 1024 * 1024
MAX_RAW = 32 * 1024 * 1024
MAX_RECEIPTS = 2688  # head plus 20 peers, at most 128 each
ENVIRONMENT = {"GOFLAGS": "-p=2", "GOMAXPROCS": "2"}
HEX = re.compile(r"[0-9a-f]{64}\Z")
IDENTITY = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}\Z")
BINDING = ("cohort_id", "attempt_id", "job_sha256")


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def canonical_digest(job):
    # Independent implementation of the published wire contract; no worker import.
    contract = {k: v for k, v in job.items() if k not in ("files",) + BINDING}
    return sha256(json.dumps(contract, sort_keys=True, separators=(",", ":"),
                             ensure_ascii=True, allow_nan=False).encode("utf-8"))


def strict_json(raw):
    def pairs(rows):
        value = {}
        for key, item in rows:
            if key in value:
                raise ValueError("duplicate JSON key")
            value[key] = item
        return value

    def constant(_value):
        raise ValueError("nonfinite JSON constant")

    def finite_float(value):
        parsed = float(value)
        if not math.isfinite(parsed):
            raise ValueError("nonfinite JSON number")
        return parsed

    return json.loads(raw, object_pairs_hook=pairs, parse_constant=constant, parse_float=finite_float)


def same_json(left, right):
    return json.dumps(left, sort_keys=True, allow_nan=False) == json.dumps(
        right, sort_keys=True, allow_nan=False)


def safe_path(value):
    return (isinstance(value, str) and bool(value) and "\\" not in value
            and not PurePosixPath(value).is_absolute()
            and ":" not in value and ".." not in PurePosixPath(value).parts
            and str(PurePosixPath(value)) == value and value != ".")


def hash_map(value):
    if not isinstance(value, dict) or not value:
        raise ValueError("nonempty source hash map required")
    if any(not safe_path(k) or not isinstance(v, str) or not HEX.fullmatch(v)
           for k, v in value.items()):
        raise ValueError("invalid source hash entry")
    return dict(value)


def finite_number(value):
    return type(value) is int or (type(value) is float and math.isfinite(value))


def test_kind(argv):
    if any(argv[i:i + 2] == ["-m", "unittest"] for i in range(len(argv) - 1)):
        return "python-unittest"
    if any(PurePosixPath(argv[i]).name in ("go", "go.exe") and argv[i + 1] == "test"
           for i in range(len(argv) - 1)):
        return "go-json" if "-json" in argv else "go-plain"
    if any(PurePosixPath(value).name in ("node", "node.exe") for value in argv) and "--test" in argv:
        return "node-tap"
    return None


def command_contract(spec):
    if not isinstance(spec, dict):
        raise ValueError("command must be an object")
    argv = spec.get("argv")
    if not isinstance(argv, list) or not argv or any(not isinstance(v, str) or not v for v in argv):
        raise ValueError("nonempty string argv required")
    cwd = spec.get("cwd", ".")
    if cwd != "." and not safe_path(cwd):
        raise ValueError("unsafe command cwd")
    if type(spec.get("expected_exit", 0)) is not int:
        raise ValueError("expected_exit must be an integer")
    timeout = spec.get("timeout_seconds", 120)
    if not finite_number(timeout) or timeout <= 0:
        raise ValueError("positive finite timeout required")
    for key in ("required_output", "forbidden_output"):
        if not isinstance(spec.get(key, []), list):
            raise ValueError("output predicates must be lists")
        for pattern in spec.get(key, []):
            if not isinstance(pattern, str):
                raise ValueError("output predicate must be a string")
            re.compile(pattern)
    if "min_tests" in spec:
        if type(spec["min_tests"]) is not int or spec["min_tests"] < 1:
            raise ValueError("min_tests must be a positive integer")
        if test_kind(argv) not in ("python-unittest", "go-json"):
            raise ValueError("min_tests requires unittest or go test -json")


def formatted_paths(job):
    result = set()
    for spec in job["commands"]:
        argv = spec["argv"]
        if PurePosixPath(argv[0]).name in ("gofmt", "gofmt.exe") and argv[1:2] == ["-w"]:
            for name in argv[2:]:
                combined = str(PurePosixPath(spec.get("cwd", ".")) / name)
                if not safe_path(name) or not safe_path(combined):
                    raise ValueError("unsupported gofmt target")
                result.add(combined)
    return result


def prepare(source, jobs, final_source=None):
    if not isinstance(source, dict) or not isinstance(source.get("archive_sha256"), str) or not HEX.fullmatch(source["archive_sha256"]):
        raise ValueError("source archive hash required")
    initial = hash_map(source.get("source_sha256"))
    if "files" in source and (type(source["files"]) is not int or source["files"] != len(initial)):
        raise ValueError("source file count mismatch")
    allowed = source.get("format_paths", [])
    if not isinstance(allowed, list) or any(not safe_path(p) for p in allowed) or len(set(allowed)) != len(allowed) or not set(allowed) <= initial.keys():
        raise ValueError("invalid format allowlist")
    approved = dict(initial)
    if final_source is not None:
        if not isinstance(final_source, dict) or final_source.get("archive_sha256") != source["archive_sha256"]:
            raise ValueError("final oracle archive mismatch")
        approved = hash_map(final_source.get("final_source_sha256"))
        if approved.keys() != initial.keys() or any(approved[p] != initial[p] for p in initial if p not in allowed):
            raise ValueError("final oracle changes unapproved source")
    if not isinstance(jobs, list) or not jobs:
        raise ValueError("nonempty expected job list required")
    if "task_count" in source and (type(source["task_count"]) is not int or source["task_count"] != len(jobs)):
        raise ValueError("source task count mismatch")
    planned = {}
    for job in jobs:
        if not isinstance(job, dict) or any(not isinstance(job.get(k), str) or not IDENTITY.fullmatch(job[k]) for k in ("id", "cohort_id", "attempt_id")):
            raise ValueError("every job requires explicit safe identity")
        if "files" in job:
            raise ValueError("source must bind through the source manifest")
        if job.get("job_sha256") != canonical_digest(job):
            raise ValueError("expected job canonical digest mismatch")
        if not isinstance(job.get("scope"), str) or not isinstance(job.get("commands"), list) or not job["commands"]:
            raise ValueError("job scope and commands required")
        for spec in job["commands"]:
            command_contract(spec)
        returned = job.get("return_files", [])
        if not isinstance(returned, list) or any(not safe_path(p) for p in returned) or len(set(returned)) != len(returned) or not set(returned) <= initial.keys():
            raise ValueError("invalid returned file contract")
        formatted = formatted_paths(job)
        if not formatted <= set(allowed):
            raise ValueError("job formats unapproved source")
        key = (job["cohort_id"], job["id"], job["attempt_id"])
        if key in planned:
            raise ValueError("duplicate planned attempt")
        expected_final = {p: approved[p] if p in formatted else digest for p, digest in initial.items()}
        planned[key] = (job, expected_final)
    return initial, planned


def execution_counts(spec, event):
    """Return independently parsed counts and outcome contradictions.

    Go minimum counts unique named tests/subtests, not repeats or output rows.
    This matches the declared counting units, not an intended-suite oracle.
    """
    kind = test_kind(spec["argv"])
    stdout, stderr = event["stdout"], event["stderr"]
    positive = spec.get("expected_exit", 0) == 0
    if kind == "python-unittest":
        found = []
        pattern = (r"(?m)^Ran ([0-9]+) tests? in [^\r\n]+\r?\n(?:[ \t]*\r?\n)*"
                   r"(OK(?: \([^\r\n]*\))?|FAILED(?: \([^\r\n]*\))?)[ \t]*\s*\Z")
        for stream in (stdout, stderr):
            found.extend(re.finditer(pattern, stream))
        if len(found) != 1:
            raise ValueError("UNITTEST_SUMMARY_INVALID")
        total = int(found[0][1])
        status = found[0][2]
        skip = re.search(r"\bskipped=([0-9]+)", status)
        skipped = int(skip[1]) if skip else 0
        if skipped > total:
            raise ValueError("UNITTEST_SKIP_COUNT_INVALID")
        if positive and not status.startswith("OK"):
            raise ValueError("UNITTEST_FAILURE_WITH_ZERO_EXIT")
        return {"format": kind, "valid": True, "tests_run": total,
                "skipped": skipped, "tests_executed": total - skipped}
    if kind == "go-json":
        active, executed, skipped = set(), set(), set()
        terminals = {}
        failed = False
        for line in stdout.splitlines():
            if not line.strip():
                continue
            row = strict_json(line)
            if not isinstance(row, dict) or not isinstance(row.get("Action"), str):
                raise ValueError("GO_JSON_EVENT_INVALID")
            action, package, test = row["Action"], row.get("Package"), row.get("Test")
            if test is None:
                if action in ("pass", "fail", "skip"):
                    if not isinstance(package, str) or not package or package in terminals:
                        raise ValueError("GO_PACKAGE_TERMINAL_INVALID")
                    terminals[package] = action
                    failed |= action == "fail"
                continue
            if not isinstance(package, str) or not package or not isinstance(test, str) or not test:
                raise ValueError("GO_TEST_IDENTITY_INVALID")
            identity = (package, test)
            if package in terminals:
                raise ValueError("GO_TEST_AFTER_PACKAGE_END")
            if action == "run":
                if identity in active:
                    raise ValueError("GO_DUPLICATE_ACTIVE_TEST")
                active.add(identity)
            elif action in ("pass", "fail", "skip"):
                if identity not in active:
                    raise ValueError("GO_TERMINAL_WITHOUT_RUN")
                active.remove(identity)
                (skipped if action == "skip" else executed).add(identity)
                failed |= action == "fail"
        if active or not {p for p, _ in executed | skipped} <= terminals.keys():
            raise ValueError("GO_INCOMPLETE_TEST_EVENTS")
        if positive and failed:
            raise ValueError("GO_FAILURE_WITH_ZERO_EXIT")
        skipped -= executed
        return {"format": kind, "valid": True, "tests_run": len(executed | skipped),
                "skipped": len(skipped), "tests_executed": len(executed),
                "packages_completed": sorted(terminals)}
    if kind == "node-tap":
        totals = {}
        for name in ("tests", "pass", "fail", "cancelled", "skipped", "todo"):
            matches = re.findall(r"(?m)^# " + name + r" ([0-9]+)\r?$", stdout)
            if len(matches) != 1:
                raise ValueError("NODE_TAP_SUMMARY_INVALID")
            totals[name] = int(matches[0])
        if totals["tests"] != sum(v for k, v in totals.items() if k != "tests"):
            raise ValueError("NODE_TAP_TOTAL_INVALID")
        if positive and (totals["fail"] or totals["cancelled"]):
            raise ValueError("NODE_FAILURE_WITH_ZERO_EXIT")
        return {"format": kind, "valid": True, "tests_run": totals["tests"],
                "skipped": totals["skipped"] + totals["todo"],
                "tests_executed": totals["pass"] + totals["fail"]}
    if kind == "go-plain":
        # No inferred execution count from text PASS; use -json for suite evidence.
        raise ValueError("GO_SUITE_REQUIRES_JSON")
    return None


def check_command(spec, event, index):
    errors = []
    result = {"index": index, "expected_exit": spec.get("expected_exit", 0)}
    if not isinstance(event, dict):
        return dict(result, verdict="REJECT", errors=["COMMAND_NOT_OBJECT"])
    if not same_json(event.get("argv"), spec["argv"]):
        errors.append("ARGV_MISMATCH")
    if event.get("cwd") != spec.get("cwd", "."):
        errors.append("CWD_MISMATCH")
    timed_out = event.get("timed_out", False)
    if type(timed_out) is not bool or timed_out:
        errors.append("TIMEOUT_OR_INVALID_FLAG")
    code = event.get("exit_code")
    if type(code) is not int or code != spec.get("expected_exit", 0):
        errors.append("EXIT_MISMATCH")
    result["observed_exit"] = code if type(code) is int else None
    if not finite_number(event.get("seconds")) or event["seconds"] < 0:
        errors.append("DURATION_INVALID")
    if not isinstance(event.get("stdout"), str) or not isinstance(event.get("stderr"), str):
        errors.append("OUTPUT_NOT_TEXT")
    else:
        output = event["stdout"] + event["stderr"]
        if not all(re.search(p, output) for p in spec.get("required_output", [])):
            errors.append("REQUIRED_OUTPUT_MISSING")
        if any(re.search(p, output) for p in spec.get("forbidden_output", [])):
            errors.append("FORBIDDEN_OUTPUT_PRESENT")
        try:
            counts = execution_counts(spec, event)
            if counts is not None:
                result["test_counts"] = counts
                minimum = spec.get("min_tests", 1)
                if (counts["format"] == "go-json" and "min_tests" not in spec
                        and spec.get("expected_exit", 0) != 0 and spec.get("required_output")):
                    minimum = 0  # Explicit diagnostic-matched compile negative control.
                if counts["tests_executed"] < minimum:
                    errors.append("EXECUTED_TEST_MINIMUM_NOT_MET")
                if counts["format"] != "node-tap" and not same_json(event.get("test_counts"), counts):
                    errors.append("RECORDED_TEST_COUNTS_MISMATCH")
            elif "min_tests" in spec or "test_counts" in event:
                errors.append("UNSUPPORTED_TEST_COUNT_CLAIM")
        except (ValueError, TypeError, KeyError):
            errors.append("TEST_EXECUTION_EVIDENCE_INVALID")
    computed = not errors
    if type(event.get("matches_expectation")) is not bool or event["matches_expectation"] != computed:
        errors.append("RECORDED_COMMAND_VERDICT_MISMATCH")
    return dict(result, verdict="PASS" if not errors else "REJECT", errors=errors)


def source_rows(rows):
    if not isinstance(rows, list):
        raise ValueError("source rows required")
    parsed = {}
    for row in rows:
        if not isinstance(row, dict) or not safe_path(row.get("path")) or row["path"] in parsed:
            raise ValueError("duplicate/invalid source path")
        if not isinstance(row.get("sha256"), str) or not HEX.fullmatch(row["sha256"]) or type(row.get("bytes")) is not int or row["bytes"] < 0:
            raise ValueError("invalid source hash/size")
        parsed[row["path"]] = row
    return parsed


def check_receipt(receipt, job, initial, final):
    errors = []
    for key, expected in (("schema", 1), ("id", job["id"]), ("scope", job["scope"]),
                          ("cohort_id", job["cohort_id"]), ("attempt_id", job["attempt_id"]),
                          ("job_sha256", canonical_digest(job)), ("binding_status", "bound"),
                          ("environment", ENVIRONMENT)):
        if not same_json(receipt.get(key), expected):
            errors.append(key.upper() + "_MISMATCH")
    if "setup_error" in receipt:
        errors.append("SETUP_ERROR_PRESENT")
    for name, expected in (("source", initial), ("final_source", final)):
        try:
            parsed = source_rows(receipt.get(name))
            if {p: row["sha256"] for p, row in parsed.items()} != expected:
                errors.append(name.upper() + "_HASH_MAP_MISMATCH")
        except ValueError:
            errors.append(name.upper() + "_ROWS_INVALID")
    try:
        final_rows = source_rows(receipt.get("final_source"))
        input_rows = source_rows(receipt.get("source"))
        if any(input_rows[p]["bytes"] != final_rows[p]["bytes"] for p in initial
               if initial[p] == final[p]):
            errors.append("UNCHANGED_SOURCE_SIZE_MISMATCH")
        returned = receipt.get("returned_files")
        if not isinstance(returned, dict) or set(returned) != set(job.get("return_files", [])):
            raise ValueError("returned file contract mismatch")
        for relative, encoded in returned.items():
            if not isinstance(encoded, str):
                raise ValueError("returned bytes must be base64")
            data = base64.b64decode(encoded, validate=True)
            if len(data) > 1024 * 1024 or sha256(data) != final[relative] or len(data) != final_rows[relative]["bytes"]:
                raise ValueError("returned bytes disagree with final oracle")
    except (ValueError, TypeError, KeyError):
        errors.append("RETURNED_FILE_EVIDENCE_INVALID")
    events = receipt.get("commands")
    commands = []
    if not isinstance(events, list):
        errors.append("COMMANDS_NOT_LIST")
    else:
        if len(events) != len(job["commands"]):
            errors.append("COMMAND_COUNT_MISMATCH")
        commands = [check_command(spec, events[i], i) for i, spec in enumerate(job["commands"]) if i < len(events)]
        if any(row["verdict"] != "PASS" for row in commands):
            errors.append("COMMAND_EXPECTATION_FAILED")
    computed = not errors
    if type(receipt.get("all_expected")) is not bool or receipt["all_expected"] != computed:
        errors.append("RECORDED_RECEIPT_VERDICT_MISMATCH")
    return {"verdict": "PASS" if not errors else "REJECT", "errors": errors,
            "commands": commands,
            "expectation_kind": "negative-control" if any(c.get("expected_exit", 0) != 0 for c in job["commands"]) else "positive"}


def reconcile(source, jobs, records, final_source=None, transport_issues=()):
    initial, planned = prepare(source, jobs, final_source)
    cohorts = {key[0] for key in planned}
    grouped = {key: [] for key in planned}
    rows, errors = [], list(transport_issues)
    for record in records:
        row = {k: record[k] for k in ("file", "sha256") if k in record}
        receipt = record.get("receipt")
        if isinstance(receipt, dict):
            row["claimed_all_expected"] = receipt.get("all_expected") if type(receipt.get("all_expected")) is bool else None
            for field in ("archive_sha256", "job_sha256"):
                value = receipt.get(field)
                if isinstance(value, str) and HEX.fullmatch(value):
                    row["claimed_" + field] = value
        if record.get("error") or not isinstance(receipt, dict):
            row.update(classification="unreadable", verdict="REJECT", errors=["RECEIPT_DECODE_FAILED"])
            errors.append("UNREADABLE_RECEIPT")
        else:
            key = tuple(receipt.get(k) for k in ("cohort_id", "id", "attempt_id"))
            safe_identity = all(isinstance(v, str) and IDENTITY.fullmatch(v) for v in key)
            if safe_identity:
                row.update(cohort_id=key[0], job=key[1], attempt_id=key[2])
            if not isinstance(receipt.get("cohort_id"), str) or receipt["cohort_id"] not in cohorts:
                row.update(classification="foreign-or-unbound", verdict="NOT_USED", errors=[])
            elif not safe_identity or key not in planned:
                row.update(classification="unplanned-attempt", verdict="REJECT", errors=["UNPLANNED_CURRENT_COHORT_ATTEMPT"])
                errors.append("UNPLANNED_CURRENT_COHORT_ATTEMPT")
            else:
                grouped[key].append(len(rows))
                job, final = planned[key]
                row.update(classification="planned", **check_receipt(receipt, job, initial, final))
                if receipt.get("archive_sha256") != source["archive_sha256"]:
                    row["errors"].append("ARCHIVE_SHA256_MISMATCH")
                    row["verdict"] = "REJECT"
        rows.append(row)
    missing, conflicts = [], []
    for key, indices in grouped.items():
        identity = dict(zip(("cohort_id", "job", "attempt_id"), key))
        if not indices:
            missing.append(identity)
        elif len(indices) > 1:
            conflicts.append(dict(identity, receipt_files=[rows[i].get("file") for i in indices]))
            for i in indices:
                rows[i]["errors"].append("DUPLICATE_PLANNED_ATTEMPT")
                rows[i]["verdict"] = "REJECT"
    passed = not (errors or missing or conflicts) and all(row["verdict"] in ("PASS", "NOT_USED") for row in rows)
    return {"schema": 1, "verdict": "PASS" if passed else "REJECT", "all_expected": passed,
            "archive_sha256": source["archive_sha256"], "expected_attempts": len(planned),
            "final_oracle": "independently-supplied" if final_source is not None else "unchanged-input",
            "errors": errors, "missing_attempts": missing, "conflicts": conflicts, "receipts": rows,
            "limitations": ["Receipt/log integrity is not authenticated by these comparisons.",
                            "Named tests/subtests are execution counts, not intended suite membership.",
                            "Foreign receipts remain visible and never satisfy a planned attempt.",
                            "Master must issue unique invocation IDs; timestamps do not prove freshness.",
                            "Collection completeness is relative to the supplied index, not a target-roster proof.",
                            "No physical-host, production-integration, or exactly-once claim."]}


def read_bounded(file, limit):
    file = Path(file)
    if file.is_symlink() or file.stat().st_size > limit:
        raise ValueError("unsafe or oversized input")
    with file.open("rb") as stream:
        data = stream.read(limit + 1)
    if len(data) > limit:
        raise ValueError("oversized input")
    return data


def decode_raw(data):
    if len(data) > MAX_COMPRESSED:
        raise ValueError("compressed receipt exceeds bound")
    decoder = zlib.decompressobj()
    raw = decoder.decompress(data, MAX_RAW + 1)
    if len(raw) > MAX_RAW or not decoder.eof or decoder.unused_data or decoder.unconsumed_tail:
        raise ValueError("truncated/concatenated/oversized receipt")
    result = strict_json(raw)
    if not isinstance(result, dict):
        raise ValueError("receipt is not an object")
    return result


def load_receipts(directory, archive, metadata=None):
    directory = Path(directory)
    if directory.is_symlink() or not directory.is_dir():
        raise ValueError("receipt directory required")
    files = sorted(directory.glob("*.json.z"))
    if len(files) > MAX_RECEIPTS:
        raise ValueError("too many receipts")
    records = []
    for file in files:
        row = {"file": file.name}
        try:
            data = read_bounded(file, MAX_COMPRESSED)
            row.update(sha256=sha256(data), receipt=decode_raw(data))
        except (OSError, ValueError, TypeError, UnicodeError, zlib.error, RecursionError):
            row["error"] = "INVALID_RAW_RECEIPT"
        records.append(row)
    issues = []
    collection = directory / "collection.json"
    if metadata is not None:
        metadata["collection_manifest_sha256"] = None
    if collection.exists():
        try:
            index_bytes = read_bounded(collection, MAX_RAW)
            if metadata is not None:
                metadata["collection_manifest_sha256"] = sha256(index_bytes)
            index = strict_json(index_bytes)
            if not isinstance(index, dict) or index.get("archive_sha256") != archive or not isinstance(index.get("targets"), list) or not index["targets"]:
                raise ValueError("invalid collection index")
            indexed, targets = {}, set()
            for target in index["targets"]:
                if not isinstance(target, dict) or not isinstance(target.get("target"), str) or target["target"] in targets:
                    raise ValueError("duplicate/invalid collection target")
                targets.add(target["target"])
                if target.get("status") != "COLLECTED":
                    issues.append("COLLECTION_TRANSPORT_INCOMPLETE")
                receipts = target.get("receipts", [])
                if not isinstance(receipts, list):
                    raise ValueError("invalid collection receipt list")
                for row in receipts:
                    if not isinstance(row, dict) or not isinstance(row.get("file"), str) or row["file"] in indexed:
                        raise ValueError("duplicate/invalid collection file")
                    indexed[row["file"]] = row.get("sha256")
            actual = {row["file"]: row.get("sha256") for row in records}
            if not same_json(indexed, actual):
                issues.append("COLLECTION_FILE_OR_HASH_MISMATCH")
        except (OSError, ValueError, TypeError, UnicodeError, RecursionError):
            issues.append("COLLECTION_INDEX_INVALID")
    else:
        issues.append("COLLECTION_INDEX_MISSING")
    return records, sorted(set(issues))


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--source", required=True)
    parser.add_argument("--jobs", required=True)
    parser.add_argument("--receipts", required=True)
    parser.add_argument("--final-source")
    parser.add_argument("--archive-sha256")
    parser.add_argument("--output")
    args = parser.parse_args(argv)
    try:
        source_bytes = read_bounded(args.source, MAX_RAW)
        jobs_bytes = read_bounded(args.jobs, MAX_RAW)
        source, jobs = strict_json(source_bytes), strict_json(jobs_bytes)
        if args.archive_sha256 and (not isinstance(source, dict) or source.get("archive_sha256") != args.archive_sha256):
            raise ValueError("pinned archive mismatch")
        final_bytes = read_bounded(args.final_source, MAX_RAW) if args.final_source else None
        final = strict_json(final_bytes) if final_bytes is not None else None
        initial, _planned = prepare(source, jobs, final)
        metadata = {}
        records, transport = load_receipts(args.receipts, source["archive_sha256"], metadata)
        report = reconcile(source, jobs, records, final, transport)
        report["inputs"] = {"source_manifest_sha256": sha256(source_bytes),
                            "jobs_manifest_sha256": sha256(jobs_bytes),
                            "final_manifest_sha256": sha256(final_bytes) if final_bytes is not None else None,
                            "reconciler_sha256": sha256(Path(__file__).read_bytes()),
                            "source_files": len(initial), **metadata}
    except (OSError, ValueError, TypeError, KeyError, UnicodeError, RecursionError, re.error) as error:
        report = {"schema": 1, "verdict": "REJECT", "all_expected": False,
                  "errors": ["INPUT_INVALID"], "error_type": type(error).__name__}
    text = json.dumps(report, indent=2, allow_nan=False) + "\n"
    if args.output:
        # Preserve previous reports and raw evidence; stdout always remains available.
        with Path(args.output).open("x", encoding="utf-8") as stream:
            stream.write(text)
    sys.stdout.write(text)
    return 0 if report["all_expected"] else 2


if __name__ == "__main__":
    raise SystemExit(main())
