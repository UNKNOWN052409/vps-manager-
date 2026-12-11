"""Negative contracts for source-bound receipts; run on the Linux cluster."""
import argparse
import json
from pathlib import Path
import sys
import tempfile
import unittest

import objective_run as runner


class ReceiptContracts(unittest.TestCase):
    def execute(self, code, *, timeout=5, limit=1024 * 1024, expected=None):
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory)
            source = base / "source"
            source.mkdir()
            (source / "input").write_text("before")
            plan = {"jobs": [{"id": "contract", "argv": [sys.executable, "-c", code],
                              "timeout_seconds": timeout, "output_limit_bytes": limit}]}
            if expected is not None:
                plan["source_sha256"] = expected
            plan_path = base / "plan.json"
            plan_path.write_text(json.dumps(plan))
            output = base / "evidence"
            result = runner.run_job(argparse.Namespace(plan=plan_path, job="contract",
                                                       root=source, output=output))
            return result, json.loads((output / "contract.json").read_text()), (
                output / "contract.log").read_bytes() if (output / "contract.log").exists() else b""

    def test_command_failure_is_not_pass(self):
        status, receipt, data = self.execute("print('failure');raise SystemExit(9)")
        self.assertEqual((status, receipt["status"], receipt["exit_code"]), (1, "FAIL", 9))
        self.assertEqual(receipt["attempts"], 1)
        self.assertEqual(receipt["log_sha256"], runner.digest(data))

    def test_successful_command_with_source_mutation_fails(self):
        status, receipt, _ = self.execute("from pathlib import Path;Path('input').write_text('after')")
        self.assertEqual(receipt["exit_code"], 0)
        self.assertEqual(status, 1)
        self.assertFalse(receipt["source_unchanged"])

    def test_timeout_is_not_skip_or_success(self):
        status, receipt, _ = self.execute("import time;time.sleep(10)", timeout=0.1)
        self.assertEqual(status, 1)
        self.assertTrue(receipt["timed_out"])
        self.assertTrue(receipt["output_reader_reaped"])

    def test_excess_output_is_bounded_and_rejected(self):
        status, receipt, data = self.execute("print('x' * 1000000)", limit=1024)
        self.assertEqual(status, 1)
        self.assertTrue(receipt["output_overflow"])
        self.assertEqual(len(data), 1024)

    def test_wrong_registered_source_does_not_execute(self):
        status, receipt, data = self.execute("print('MUST_NOT_EXECUTE')", expected="0" * 64)
        self.assertEqual(status, 1)
        self.assertIsNone(receipt["exit_code"])
        self.assertEqual(data, b"")
        self.assertIn("manifest", receipt["error"])

    def test_package_and_subtest_denominators_are_separate(self):
        raw = b'\n'.join(json.dumps(row).encode() for row in [
            {"Action": "pass", "Package": "p", "Test": "TestA"},
            {"Action": "pass", "Package": "p", "Test": "TestA/child"},
            {"Action": "pass", "Package": "p"},
            {"Action": "skip", "Package": "q", "Test": "TestOptional"}])
        counts = runner.go_events(raw)
        self.assertEqual(counts["counts"]["pass"], 2)
        self.assertEqual(counts["counts"]["package_pass"], 1)
        self.assertEqual(counts["counts"]["skip"], 1)
        self.assertEqual(counts["root_test_counts"], {"pass": 1, "fail": 0, "skip": 1})
        self.assertEqual(counts["subtest_counts"], {"pass": 1, "fail": 0, "skip": 0})

    def test_directory_symlink_target_is_source_bound(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "data").mkdir()
            (root / "link").symlink_to("data", target_is_directory=True)
            before = runner.manifest(root)
            (root / "link").unlink()
            (root / "link").symlink_to("elsewhere", target_is_directory=True)
            self.assertNotEqual(before["sha256"], runner.manifest(root)["sha256"])
            self.assertIn({"path": "link", "symlink": "data"}, before["files"])


if __name__ == "__main__":
    unittest.main()
