"""Receipt/event binding tests without executing shell, SSH or test jobs."""
import base64
from contextlib import redirect_stdout
import hashlib
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import zlib

import run_source_job
from packet_worker import FORCED_GO_ENV, canonical_job_sha256, receipt_binding


class SourceJobBindingTests(unittest.TestCase):
    def run_job(self, root, attempt, verdict=True, corrupt_binding=False):
        job = {"id": "fixture-job", "scope": "runner regression", "cohort_id": "final03",
               "attempt_id": attempt, "commands": [{"argv": ["fixture-command"]}]}
        job["job_sha256"] = canonical_job_sha256(job)
        encoded = base64.b64encode(json.dumps(job).encode()).decode()
        seen = []

        def worker(packet, emit):
            self.assertFalse(emit)
            self.assertEqual({key: os.environ[key] for key in FORCED_GO_ENV}, FORCED_GO_ENV)
            seen.append(packet)
            result = {"all_expected": verdict, "environment": dict(FORCED_GO_ENV),
                      **receipt_binding(packet)}
            if corrupt_binding:
                result["attempt_id"] = "wrong-attempt"
            return result

        output = io.StringIO()
        with patch.object(run_source_job, "__file__", str(root / "scripts/reality/run_source_job.py")), \
                patch.object(run_source_job.sys, "argv", ["run_source_job.py", encoded]), \
                patch.object(run_source_job, "run_packet", side_effect=worker), \
                patch.dict(os.environ, {"GOFLAGS": "-run=^NONE$", "GOMAXPROCS": "99"}), \
                redirect_stdout(output):
            code = run_source_job.main()
        return job, seen, code, json.loads(output.getvalue())

    def prepare_root(self, directory):
        root = Path(directory)
        (root / "fixture.txt").write_bytes(b"source")
        (root / "snapshot-manifest.json").write_text(json.dumps({
            "archive_sha256": "a" * 64,
            "files": {"fixture.txt": hashlib.sha256(b"source").hexdigest()},
        }))
        return root

    def test_failed_and_successful_attempts_have_matching_durable_event_bindings(self):
        with tempfile.TemporaryDirectory() as directory:
            root = self.prepare_root(directory)
            events = {}
            for attempt, verdict in [("a1", False), ("a2", True)]:
                job, seen, code, event = self.run_job(root, attempt, verdict)
                self.assertEqual(code, 0)  # Transport success, including known test failure.
                self.assertEqual(base64.b64decode(seen[0]["files"]["fixture.txt"]), b"source")
                self.assertEqual(event["all_expected"], verdict)
                self.assertEqual(event["environment"], FORCED_GO_ENV)
                self.assertEqual(event["job_sha256"], canonical_job_sha256(job))
                events[attempt] = event
            files = list((root / "verification-results").glob("*.json.z"))
            self.assertEqual(len(files), 2)
            for path in files:
                receipt = json.loads(zlib.decompress(path.read_bytes()))
                event = events[receipt["attempt_id"]]
                for key in ("cohort_id", "attempt_id", "job_sha256", "binding_status",
                            "archive_sha256", "all_expected", "environment"):
                    self.assertEqual(receipt[key], event[key])

    def test_worker_binding_conflict_is_not_saved_as_requested_attempt(self):
        with tempfile.TemporaryDirectory() as directory:
            root = self.prepare_root(directory)
            with self.assertRaisesRegex(ValueError, "binding differs"):
                self.run_job(root, "a1", corrupt_binding=True)
            self.assertFalse((root / "verification-results").exists())


if __name__ == "__main__":
    unittest.main()
