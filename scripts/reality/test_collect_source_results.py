import base64
import json
import unittest
import zlib

from collect_source_results import decode_receipt


class ReceiptTests(unittest.TestCase):
    def encoded(self, record):
        return base64.b64encode(zlib.compress(json.dumps(record).encode())).decode()

    def test_failed_receipt_preserved(self):
        record = {"archive_sha256": "a" * 64, "all_expected": False}
        _, decoded = decode_receipt(self.encoded(record), "a" * 64)
        self.assertFalse(decoded["all_expected"])

    def test_non_object_receipt_rejected(self):
        with self.assertRaises(ValueError):
            decode_receipt(self.encoded([]), "a" * 64)

    def test_other_snapshot_rejected(self):
        with self.assertRaises(ValueError):
            decode_receipt(self.encoded({"archive_sha256": "b" * 64}), "a" * 64)

    def test_truncated_and_concatenated_streams_rejected(self):
        data = zlib.compress(b'{"archive_sha256":"' + b'a' * 64 + b'"}')
        for invalid in [data[:-1], data + data, data + b"junk"]:
            with self.subTest(length=len(invalid)), self.assertRaises(ValueError):
                decode_receipt(base64.b64encode(invalid).decode(), "a" * 64)


class CollectionTransportTests(unittest.TestCase):
    def record(self, attempt, verdict, cohort="final03"):
        return {"archive_sha256": "a" * 64, "id": "same-job", "node": "fixture-node",
                "cohort_id": cohort, "attempt_id": attempt, "job_sha256": "b" * 64,
                "binding_status": "bound", "all_expected": verdict, "commands": []}

    def collect_rows(self, output, records):
        from types import SimpleNamespace
        from unittest.mock import patch
        import collect_source_results
        rows = [{"name": "fixture-" + str(index) + ".json.z",
                 "data": base64.b64encode(zlib.compress(json.dumps(record).encode())).decode()}
                for index, record in enumerate(records)]
        with patch.object(collect_source_results, "registered_targets", return_value=[]), \
                patch.object(collect_source_results.subprocess, "run", return_value=SimpleNamespace(
                    returncode=0, stdout=json.dumps(rows).encode())), \
                patch("builtins.print"):
            status = collect_source_results.collect("a" * 64, output)
        return status, json.loads((output / "collection.json").read_text())

    def test_all_cohorts_attempts_failures_and_legacy_receipts_retained(self):
        from pathlib import Path
        import tempfile
        records = [self.record("a1", True, "old-run"), self.record("a1", False),
                   self.record("a2", True),
                   {"archive_sha256": "a" * 64, "id": "legacy", "all_expected": False}]
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            status, collection = self.collect_rows(output, records)
            self.assertTrue(status)  # Only transport succeeded.
            self.assertNotIn("all_expected", collection)
            receipts = collection["targets"][0]["receipts"]
            self.assertEqual(len(receipts), 4)
            self.assertEqual([item["all_expected"] for item in receipts], [True, False, True, False])
            for item, original in zip(receipts, records):
                for key in ("cohort_id", "attempt_id", "job_sha256"):
                    self.assertEqual(item[key], original.get(key))
                raw = (output / item["file"]).read_bytes()
                self.assertEqual(json.loads(zlib.decompress(raw)), original)
            self.assertEqual(receipts[-1]["binding_status"], "legacy_unbound")

    def test_empty_collection_is_not_a_test_verdict(self):
        from pathlib import Path
        import tempfile
        with tempfile.TemporaryDirectory() as directory:
            status, collection = self.collect_rows(Path(directory), [])
        self.assertTrue(status)
        self.assertEqual(collection["targets"][0]["receipts"], [])
        self.assertNotIn("all_expected", collection)

    def test_conflicting_immutable_filename_is_not_overwritten(self):
        from pathlib import Path
        import tempfile
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            self.collect_rows(output, [self.record("a1", True)])
            status, collection = self.collect_rows(output, [self.record("a1", False)])
            self.assertFalse(status)
            self.assertEqual(collection["targets"][0]["status"], "COLLECTION_FAILED")
            raw = next(output.glob("*.json.z")).read_bytes()
            self.assertTrue(json.loads(zlib.decompress(raw))["all_expected"])


if __name__ == "__main__":
    unittest.main()
