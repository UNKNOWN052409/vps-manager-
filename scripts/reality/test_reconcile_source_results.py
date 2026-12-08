"""Hermetic adversarial fixtures for offline reconciliation; no child processes."""
import base64
from contextlib import redirect_stdout
import copy
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import zlib

import reconcile_source_results as review


DATA = b"package fixture\n"


def encoded(data):
    return base64.b64encode(data).decode("ascii")


def go_events(rows):
    return "\n".join(json.dumps(row) for row in rows) + "\n"


def go_test_log(action="pass", repeated=1, package_end=True):
    rows = []
    for _ in range(repeated):
        rows += [{"Action": "run", "Package": "fixture/p", "Test": "TestProperty"},
                 {"Action": action, "Package": "fixture/p", "Test": "TestProperty"}]
    if package_end:
        rows.append({"Action": "fail" if action == "fail" else "pass", "Package": "fixture/p"})
    return go_events(rows)


class ReconciliationFixture:
    def fixture(self):
        source = {"archive_sha256": "a" * 64, "files": 1, "task_count": 1,
                  "source_sha256": {"fixture.go": review.sha256(DATA)},
                  "format_paths": ["fixture.go"]}
        spec = {"argv": ["python3", "-m", "unittest", "fixture_test"],
                "min_tests": 2, "required_output": ["OK"], "timeout_seconds": 60}
        job = {"id": "job-one", "scope": "fixture scope", "commands": [spec],
               "cohort_id": "final03", "attempt_id": "attempt-01",
               "return_files": ["fixture.go"]}
        job["job_sha256"] = review.canonical_digest(job)
        event = {"argv": list(spec["argv"]), "cwd": ".", "exit_code": 0,
                 "stdout": "", "stderr": "Ran 2 tests in 0.01s\n\nOK\n", "seconds": 0.02,
                 "matches_expectation": True,
                 "test_counts": {"format": "python-unittest", "valid": True,
                                 "tests_run": 2, "skipped": 0, "tests_executed": 2}}
        row = {"path": "fixture.go", "sha256": review.sha256(DATA), "bytes": len(DATA)}
        receipt = {"schema": 1, "archive_sha256": source["archive_sha256"],
                   "id": job["id"], "scope": job["scope"], "cohort_id": job["cohort_id"],
                   "attempt_id": job["attempt_id"], "job_sha256": job["job_sha256"],
                   "binding_status": "bound", "environment": dict(review.ENVIRONMENT),
                   "source": [dict(row)], "final_source": [dict(row)],
                   "returned_files": {"fixture.go": encoded(DATA)},
                   "commands": [event], "all_expected": True}
        return source, [job], [{"file": "peer--job-01.json.z", "sha256": "b" * 64, "receipt": receipt}]

    def bind(self, job, receipt):
        job["job_sha256"] = review.canonical_digest(job)
        receipt["job_sha256"] = job["job_sha256"]

    def run_fixture(self, values=None, **kwargs):
        return review.reconcile(*(values or self.fixture()), **kwargs)

    def rejected(self, values, **kwargs):
        report = self.run_fixture(values, **kwargs)
        self.assertFalse(report["all_expected"])
        self.assertEqual(report["verdict"], "REJECT")
        return report


class ReconciliationTests(ReconciliationFixture, unittest.TestCase):
    def test_complete_exact_attempt_passes(self):
        report = self.run_fixture()
        self.assertTrue(report["all_expected"])
        self.assertEqual(report["receipts"][0]["expectation_kind"], "positive")

    def test_canonical_digest_fixed_vector_and_binding_exclusions(self):
        job = {"scope": "s", "id": "a", "commands": [{"argv": ["echo", "ok"]}]}
        expected = "90d0d26af19bb542fcbbbedc70bba51b848c214e97368a3599ecf7f76bbc9bf8"
        self.assertEqual(review.canonical_digest(job), expected)
        self.assertEqual(review.canonical_digest(dict(job, cohort_id="c", attempt_id="a", job_sha256="x", files={})), expected)
        changed = copy.deepcopy(job)
        changed["commands"][0]["expected_exit"] = 1
        self.assertNotEqual(review.canonical_digest(changed), expected)

    def test_mismatched_archive_digest_environment_and_scope_reject(self):
        for field, value in [("archive_sha256", "c" * 64), ("job_sha256", "c" * 64),
                             ("scope", "different"), ("binding_status", "legacy_unbound"),
                             ("environment", {"GOFLAGS": "-run=Never", "GOMAXPROCS": "2"}),
                             ("schema", True)]:
            with self.subTest(field=field):
                values = self.fixture()
                values[2][0]["receipt"][field] = value
                self.rejected(values)

    def test_foreign_cohort_retained_but_cannot_fill_missing(self):
        values = self.fixture()
        values[2][0]["receipt"]["cohort_id"] = "old-cohort"
        report = self.rejected(values)
        self.assertEqual(report["receipts"][0]["verdict"], "NOT_USED")
        self.assertEqual(len(report["missing_attempts"]), 1)

    def test_foreign_failure_does_not_replace_or_erase_current_receipt(self):
        values = self.fixture()
        foreign = copy.deepcopy(values[2][0])
        foreign["file"] = "old.json.z"
        foreign["receipt"]["cohort_id"] = "old-cohort"
        foreign["receipt"]["all_expected"] = False
        values[2].append(foreign)
        report = self.run_fixture(values)
        self.assertTrue(report["all_expected"])
        self.assertEqual(len(report["receipts"]), 2)
        self.assertEqual(report["receipts"][1]["classification"], "foreign-or-unbound")

    def test_wrong_attempt_is_unplanned_and_expected_attempt_missing(self):
        values = self.fixture()
        values[2][0]["receipt"]["attempt_id"] = "attempt-02"
        report = self.rejected(values)
        self.assertEqual(report["errors"], ["UNPLANNED_CURRENT_COHORT_ATTEMPT"])
        self.assertEqual(len(report["missing_attempts"]), 1)

    def test_empty_collection_never_passes(self):
        source, jobs, _records = self.fixture()
        self.rejected((source, jobs, []))

    def test_identical_duplicate_receipts_reject_without_deduplication(self):
        values = self.fixture()
        duplicate = copy.deepcopy(values[2][0])
        duplicate["file"] = "alias--job-01.json.z"
        values[2].append(duplicate)
        report = self.rejected(values)
        self.assertEqual(len(report["conflicts"]), 1)
        self.assertEqual(len(report["receipts"]), 2)
        self.assertTrue(all(row["verdict"] == "REJECT" for row in report["receipts"]))

    def test_failed_attempt_cannot_be_replaced_by_later_success(self):
        source, jobs, records = self.fixture()
        retry = copy.deepcopy(jobs[0])
        retry["attempt_id"] = "attempt-02"
        success = copy.deepcopy(records[0])
        success["file"] = "retry.json.z"
        success["receipt"]["attempt_id"] = "attempt-02"
        jobs.append(retry)
        source["task_count"] = 2
        failed = records[0]["receipt"]
        failed["commands"][0].update(exit_code=1, matches_expectation=False)
        failed["all_expected"] = False
        records.append(success)
        report = self.rejected((source, jobs, records))
        self.assertFalse(report["missing_attempts"])
        self.assertEqual([r["verdict"] for r in report["receipts"]], ["REJECT", "PASS"])

    def test_argv_cwd_and_command_count_are_exact(self):
        for change in ("argv", "cwd", "omit", "extra"):
            with self.subTest(change=change):
                values = self.fixture()
                commands = values[2][0]["receipt"]["commands"]
                if change == "argv":
                    commands[0]["argv"].append("-k=Never")
                elif change == "cwd":
                    commands[0]["cwd"] = "other"
                elif change == "omit":
                    commands.clear()
                else:
                    commands.append(copy.deepcopy(commands[0]))
                self.rejected(values)

    def test_null_bool_string_or_float_exit_cannot_pass(self):
        for code in (None, False, "0", 0.0):
            with self.subTest(code=code):
                values = self.fixture()
                values[2][0]["receipt"]["commands"][0]["exit_code"] = code
                self.rejected(values)

    def test_timeout_never_passes_partial_success_output(self):
        for flag in (True, 1, "false", None):
            with self.subTest(flag=flag):
                values = self.fixture()
                values[2][0]["receipt"]["commands"][0]["timed_out"] = flag
                self.rejected(values)

    def test_missing_nonfinite_or_negative_duration_rejects(self):
        for duration in (None, float("inf"), float("nan"), -1, True):
            with self.subTest(duration=duration):
                values = self.fixture()
                values[2][0]["receipt"]["commands"][0]["seconds"] = duration
                self.rejected(values)

    def test_required_and_forbidden_output_recomputed(self):
        for key, pattern in (("required_output", "NEVER_PRESENT"), ("forbidden_output", "OK")):
            values = self.fixture()
            values[1][0]["commands"][0][key] = [pattern]
            self.bind(values[1][0], values[2][0]["receipt"])
            self.rejected(values)

    def test_false_recorded_verdicts_and_setup_error_reject(self):
        for change in ("command", "receipt", "setup"):
            values = self.fixture()
            receipt = values[2][0]["receipt"]
            if change == "command":
                receipt["commands"][0]["matches_expectation"] = False
            elif change == "receipt":
                receipt["all_expected"] = 1
            else:
                receipt["setup_error"] = "fixture"
            self.rejected(values)

    def test_source_path_set_hashes_duplicates_and_bool_sizes_reject(self):
        for field in ("source", "final_source"):
            for change in ("missing", "extra", "duplicate", "hash", "size"):
                with self.subTest(field=field, change=change):
                    values = self.fixture()
                    rows = values[2][0]["receipt"][field]
                    if change == "missing":
                        rows.clear()
                    elif change == "extra":
                        rows.append(dict(rows[0], path="extra.go"))
                    elif change == "duplicate":
                        rows.append(dict(rows[0]))
                    elif change == "hash":
                        rows[0]["sha256"] = "d" * 64
                    else:
                        rows[0]["bytes"] = True
                    self.rejected(values)

    def test_unchanged_source_sizes_must_agree(self):
        values = self.fixture()
        values[2][0]["receipt"]["source"][0]["bytes"] += 1
        self.rejected(values)

    def test_returned_bytes_are_hashed_not_trusted(self):
        for change in ("different", "invalid", "missing", "extra", "size"):
            values = self.fixture()
            receipt = values[2][0]["receipt"]
            if change == "different":
                receipt["returned_files"]["fixture.go"] = encoded(b"other")
            elif change == "invalid":
                receipt["returned_files"]["fixture.go"] = "%%%"
            elif change == "missing":
                receipt["returned_files"].clear()
            elif change == "extra":
                receipt["returned_files"]["extra.go"] = encoded(DATA)
            else:
                receipt["final_source"][0]["bytes"] += 1
            self.rejected(values)

    def test_formatting_requires_explicit_pinned_final_hash_oracle(self):
        source, jobs, records = self.fixture()
        job, receipt = jobs[0], records[0]["receipt"]
        job["commands"].insert(0, {"argv": ["gofmt", "-w", "fixture.go"]})
        receipt["commands"].insert(0, {"argv": ["gofmt", "-w", "fixture.go"], "cwd": ".",
                                        "exit_code": 0, "seconds": 0.01, "stdout": "", "stderr": "",
                                        "matches_expectation": True})
        self.bind(job, receipt)
        changed = DATA + b"\n"
        receipt["final_source"][0].update(sha256=review.sha256(changed), bytes=len(changed))
        receipt["returned_files"]["fixture.go"] = encoded(changed)
        self.rejected((source, jobs, records))
        oracle = {"archive_sha256": source["archive_sha256"],
                  "final_source_sha256": {"fixture.go": review.sha256(changed)}}
        self.assertTrue(self.run_fixture((source, jobs, records), final_source=oracle)["all_expected"])
        source["format_paths"] = []
        with self.assertRaises(ValueError):
            self.run_fixture((source, jobs, records), final_source=oracle)

    def test_final_oracle_cannot_authorize_nonformatting_job_mutation(self):
        source, jobs, records = self.fixture()
        changed = DATA + b"\n"
        receipt = records[0]["receipt"]
        receipt["final_source"][0].update(sha256=review.sha256(changed), bytes=len(changed))
        receipt["returned_files"]["fixture.go"] = encoded(changed)
        oracle = {"archive_sha256": source["archive_sha256"],
                  "final_source_sha256": {"fixture.go": review.sha256(changed)}}
        self.rejected((source, jobs, records), final_source=oracle)
        for invalid in (dict(oracle, archive_sha256="f" * 64),
                        dict(oracle, final_source_sha256={})):
            with self.assertRaises(ValueError):
                self.run_fixture((source, jobs, records), final_source=invalid)

    def test_unittest_zero_skips_missing_or_forged_count_reject(self):
        for output in ("Ran 0 tests in 0s\n\nOK\n", "Ran 2 tests in 0s\n\nOK (skipped=2)\n", "PASS OK\n"):
            values = self.fixture()
            values[2][0]["receipt"]["commands"][0]["stderr"] = output
            self.rejected(values)
        values = self.fixture()
        values[2][0]["receipt"]["commands"][0]["test_counts"]["tests_executed"] = 100
        self.rejected(values)

    def test_unittest_failure_summary_cannot_pass_with_exit_zero(self):
        values = self.fixture()
        values[1][0]["commands"][0]["required_output"] = []
        self.bind(values[1][0], values[2][0]["receipt"])
        values[2][0]["receipt"]["commands"][0]["stderr"] = "Ran 2 tests in 0s\n\nFAILED (failures=1)\n"
        self.rejected(values)

    def test_explicit_counted_negative_control_preserved(self):
        values = self.fixture()
        spec = values[1][0]["commands"][0]
        spec.update(expected_exit=1, required_output=["FAILED"])
        receipt = values[2][0]["receipt"]
        receipt["commands"][0].update(exit_code=1, stderr="Ran 2 tests in 0s\n\nFAILED (failures=2)\n")
        self.bind(values[1][0], receipt)
        report = self.run_fixture(values)
        self.assertTrue(report["all_expected"])
        self.assertEqual(report["receipts"][0]["expectation_kind"], "negative-control")

    def go_fixture(self, log=None, minimum=1):
        values = self.fixture()
        spec = values[1][0]["commands"][0]
        spec.update(argv=["go", "test", "-json", "./..."], required_output=[], min_tests=minimum)
        event = values[2][0]["receipt"]["commands"][0]
        event.update(argv=list(spec["argv"]), stdout=go_test_log() if log is None else log, stderr="")
        event["test_counts"] = {"format": "go-json", "valid": True, "tests_run": 1,
                                "skipped": 0, "tests_executed": 1, "packages_completed": ["fixture/p"]}
        self.bind(values[1][0], values[2][0]["receipt"])
        return values

    def test_go_json_real_paired_completions_pass(self):
        self.assertTrue(self.run_fixture(self.go_fixture())["all_expected"])

    def test_plain_go_suite_has_no_inferred_pass_count(self):
        values = self.go_fixture()
        spec = values[1][0]["commands"][0]
        spec["argv"].remove("-json")
        spec.pop("min_tests")
        event = values[2][0]["receipt"]["commands"][0]
        event["argv"] = list(spec["argv"])
        event["stdout"] = "PASS\n"
        self.bind(values[1][0], values[2][0]["receipt"])
        self.rejected(values)

    def test_go_repeats_do_not_inflate_minimum(self):
        self.rejected(self.go_fixture(go_test_log(repeated=5), minimum=2))

    def test_go_empty_skipped_partial_and_output_only_reject(self):
        logs = ["", go_test_log(action="skip"), go_test_log(package_end=False),
                go_events([{"Action": "output", "Package": "fixture/p", "Output": "PASS"}]),
                go_events([{"Action": "pass", "Package": "fixture/p", "Test": "TestProperty"}]),
                "PASS\n", "null\n"]
        for log in logs:
            with self.subTest(log=log):
                self.rejected(self.go_fixture(log))

    def test_go_failed_test_or_package_with_zero_exit_rejects(self):
        self.rejected(self.go_fixture(go_test_log(action="fail")))
        log = go_test_log().replace('"Action": "pass", "Package": "fixture/p"}',
                                    '"Action": "fail", "Package": "fixture/p"}')
        self.rejected(self.go_fixture(log))

    def test_go_compilation_negative_control_requires_explicit_diagnostic(self):
        values = self.go_fixture(go_events([{"Action": "fail", "Package": "fixture/p"}]))
        spec = values[1][0]["commands"][0]
        spec.pop("min_tests")
        spec.update(expected_exit=1, required_output=["build failed"])
        event = values[2][0]["receipt"]["commands"][0]
        event.update(exit_code=1, stderr="build failed")
        event["test_counts"].update(tests_run=0, tests_executed=0)
        self.bind(values[1][0], values[2][0]["receipt"])
        self.assertTrue(self.run_fixture(values)["all_expected"])
        event["stderr"] = ""
        self.rejected(values)

    def test_node_tap_positive_and_zero_rejected(self):
        values = self.fixture()
        spec = values[1][0]["commands"][0]
        spec.pop("min_tests")
        spec.update(argv=["node", "--test", "fixture.cjs"], required_output=[])
        event = values[2][0]["receipt"]["commands"][0]
        event.pop("test_counts")
        event.update(argv=list(spec["argv"]), stderr="", stdout=(
            "TAP version 13\n# tests 1\n# pass 1\n# fail 0\n# cancelled 0\n# skipped 0\n# todo 0\n"))
        self.bind(values[1][0], values[2][0]["receipt"])
        self.assertTrue(self.run_fixture(values)["all_expected"])
        event["stdout"] = event["stdout"].replace("tests 1", "tests 0").replace("pass 1", "pass 0")
        self.rejected(values)

    def test_bad_expected_exit_minimum_timeout_and_digest_contracts_reject(self):
        for field, value in [("expected_exit", None), ("expected_exit", True), ("min_tests", 0),
                             ("min_tests", False), ("timeout_seconds", float("inf")),
                             ("timeout_seconds", 0)]:
            values = self.fixture()
            values[1][0]["commands"][0][field] = value
            if value != float("inf"):
                self.bind(values[1][0], values[2][0]["receipt"])
            with self.subTest(field=field, value=value), self.assertRaises(ValueError):
                self.run_fixture(values)
        values = self.fixture()
        values[1][0]["job_sha256"] = "b" * 64
        with self.assertRaises(ValueError):
            self.run_fixture(values)

    def test_duplicate_plan_unbound_plan_and_bad_task_count_reject(self):
        for change in ("duplicate", "unbound", "count"):
            values = self.fixture()
            if change == "duplicate":
                values[1].append(copy.deepcopy(values[1][0]))
                values[0]["task_count"] = 2
            elif change == "unbound":
                values[1][0].pop("attempt_id")
            else:
                values[0]["task_count"] = 2
            with self.assertRaises(ValueError):
                self.run_fixture(values)

    def test_malformed_current_identity_or_unreadable_receipt_rejects(self):
        values = self.fixture()
        values[2][0]["receipt"]["attempt_id"] = []
        self.rejected(values)
        values = self.fixture()
        values[2].append({"file": "invalid.json.z", "error": "fixture"})
        report = self.rejected(values)
        self.assertEqual(len(report["receipts"]), 2)

    def test_raw_output_never_copied_to_report(self):
        values = self.fixture()
        values[2][0]["receipt"]["commands"][0]["stdout"] = "SECRET_FIXTURE_TOKEN\n"
        report = self.run_fixture(values)
        self.assertTrue(report["all_expected"])
        self.assertNotIn("SECRET_FIXTURE_TOKEN", json.dumps(report))


class FileEvidenceTests(ReconciliationFixture, unittest.TestCase):
    def test_strict_decoder_duplicate_nonfinite_nonobject_truncated_reject(self):
        for raw in (b'{"id":"a","id":"b"}', b'{"x":NaN}', b'{"x":1e999}', b'[]'):
            with self.subTest(raw=raw), self.assertRaises(ValueError):
                review.decode_raw(zlib.compress(raw))
        data = zlib.compress(b'{}')
        for raw in (data[:-1], data + data, data + b"junk"):
            with self.assertRaises(ValueError):
                review.decode_raw(raw)
        with patch.object(review, "MAX_RAW", 4), self.assertRaises(ValueError):
            review.decode_raw(zlib.compress(b'{"large": "fixture"}'))
        with patch.object(review, "MAX_COMPRESSED", 1), self.assertRaises(ValueError):
            review.decode_raw(data)

    def write_collection(self, directory, values=None):
        source, jobs, records = values or self.fixture()
        items = []
        for record in records:
            data = zlib.compress(json.dumps(record["receipt"]).encode())
            (directory / record["file"]).write_bytes(data)
            items.append({"file": record["file"], "sha256": review.sha256(data), "all_expected": True})
        collection = {"archive_sha256": source["archive_sha256"],
                      "targets": [{"target": "fixture-peer", "status": "COLLECTED", "receipts": items}]}
        (directory / "collection.json").write_text(json.dumps(collection))
        return source, jobs, collection

    def test_missing_index_transport_failure_and_omitted_file_reject(self):
        for change in ("missing-index", "transport", "missing-file", "wrong-hash", "unindexed"):
            with self.subTest(change=change), tempfile.TemporaryDirectory() as temporary:
                directory = Path(temporary)
                source, jobs, collection = self.write_collection(directory)
                if change == "missing-index":
                    (directory / "collection.json").unlink()
                elif change == "missing-file":
                    next(directory.glob("*.json.z")).unlink()
                elif change == "unindexed":
                    next(directory.glob("*.json.z")).rename(directory / "other.json.z")
                else:
                    if change == "transport":
                        collection["targets"].append({"target": "peer-unreachable", "status": "TRANSPORT_FAILED"})
                    else:
                        collection["targets"][0]["receipts"][0]["sha256"] = "e" * 64
                    (directory / "collection.json").write_text(json.dumps(collection))
                records, issues = review.load_receipts(directory, source["archive_sha256"])
                self.assertTrue(issues)
                self.rejected((source, jobs, records), transport_issues=issues)

    def test_collection_duplicate_target_or_file_is_not_deduplicated(self):
        for duplicate in ("target", "file"):
            with tempfile.TemporaryDirectory() as temporary:
                directory = Path(temporary)
                source, jobs, collection = self.write_collection(directory)
                if duplicate == "target":
                    collection["targets"].append(copy.deepcopy(collection["targets"][0]))
                else:
                    target = collection["targets"][0]
                    target["receipts"].append(copy.deepcopy(target["receipts"][0]))
                (directory / "collection.json").write_text(json.dumps(collection))
                records, issues = review.load_receipts(directory, source["archive_sha256"])
                self.assertIn("COLLECTION_INDEX_INVALID", issues)
                self.rejected((source, jobs, records), transport_issues=issues)

    def test_index_success_claim_cannot_override_failed_raw_receipt(self):
        values = self.fixture()
        receipt = values[2][0]["receipt"]
        receipt["commands"][0].update(exit_code=1, matches_expectation=False)
        receipt["all_expected"] = False
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary)
            source, jobs, _ = self.write_collection(directory, values)
            records, issues = review.load_receipts(directory, source["archive_sha256"])
            self.assertFalse(issues)
            self.rejected((source, jobs, records), transport_issues=issues)

    def test_cli_exit_report_hashes_and_exclusive_output(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary)
            source, jobs, _ = self.write_collection(directory)
            source_file, jobs_file = directory / "source.json", directory / "jobs.json"
            source_file.write_text(json.dumps(source))
            jobs_file.write_text(json.dumps(jobs))
            output_file = directory / "review.json"
            args = ["--source", str(source_file), "--jobs", str(jobs_file),
                    "--receipts", str(directory), "--archive-sha256", "a" * 64,
                    "--output", str(output_file)]
            with redirect_stdout(io.StringIO()):
                code = review.main(args)
            self.assertEqual(code, 0)
            report = json.loads(output_file.read_text())
            self.assertEqual(report["inputs"]["source_manifest_sha256"], review.sha256(source_file.read_bytes()))
            self.assertEqual(report["inputs"]["jobs_manifest_sha256"], review.sha256(jobs_file.read_bytes()))
            self.assertEqual(report["inputs"]["collection_manifest_sha256"], review.sha256((directory / "collection.json").read_bytes()))
            before = output_file.read_bytes()
            with self.assertRaises(FileExistsError), redirect_stdout(io.StringIO()):
                review.main(args)
            self.assertEqual(output_file.read_bytes(), before)
            args[-1] = str(directory / "reject.json")
            args[args.index("--archive-sha256") + 1] = "f" * 64
            with redirect_stdout(io.StringIO()):
                self.assertEqual(review.main(args), 2)
            self.assertFalse(json.loads((directory / "reject.json").read_text())["all_expected"])


if __name__ == "__main__":
    unittest.main()
