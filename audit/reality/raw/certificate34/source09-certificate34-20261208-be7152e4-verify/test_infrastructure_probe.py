"""Focused behavioural contracts. Master executes; no application mocks claim infra coverage.

These are helper unit/fixture tests, not the compiled-binary integration packet.
No skips: missing isolation or binaries are tested as BLOCKED by the real runner.
"""

import importlib.util
import json
from pathlib import Path
import platform
import sys
import tempfile
import unittest


SPEC = importlib.util.spec_from_file_location("infrastructure_probe", Path(__file__).with_name("infrastructure_probe.py"))
probe = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(probe)


class ProbeContracts(unittest.TestCase):
    def test_non_200_never_positive(self):
        for status in (201, 400, 401, 403, 404, 500, 502, 504):
            with self.subTest(status=status), self.assertRaises(AssertionError):
                probe.positive_json(status, {"success": True})

    def test_200_error_or_false_never_positive(self):
        for body in ({"error": "failed"}, {"error": ""}, {"success": False}, "ok", None):
            with self.subTest(body=body), self.assertRaises(AssertionError):
                probe.positive_json(200, body)

    def test_command_needs_explicit_success(self):
        with self.assertRaises(AssertionError):
            probe.positive_json(200, {"output": "looks fine"}, success=True)
        self.assertEqual(probe.positive_json(200, {"success": True}, success=True), {"success": True})

    def test_missing_checks_are_blocked_not_successful_skips(self):
        evidence = probe.Evidence({})
        evidence.check("health", lambda: {"http_status": 200})
        result = evidence.finish()
        self.assertEqual(result["status"], "BLOCKED")
        self.assertEqual(result["exit_code"], 3)
        self.assertFalse(result["required_checks_passed"])
        self.assertEqual(result["checks"]["exec_true"]["status"], "BLOCKED")

    def test_observed_failure_dominates_blocked(self):
        evidence = probe.Evidence({})
        evidence.check("exec_true", lambda: probe.positive_json(502, {"error": "deadline"}, True))
        self.assertEqual(evidence.finish()["status"], "FAIL")

    def test_runtime_unavailable_is_blocked(self):
        evidence = probe.Evidence({})
        def missing():
            raise probe.Blocked("binary or runtime unavailable")
        evidence.check("sentry_processes", missing)
        result = evidence.finish()
        self.assertEqual(result["checks"]["sentry_processes"]["status"], "BLOCKED")
        self.assertEqual(result["exit_code"], 3)

    def test_manifest_fixture_hashes_and_mismatch(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            sources = root / "source"
            sources.mkdir()
            hashes = {}
            for relative in probe.REQUIRED_SOURCES:
                p = sources / relative
                p.parent.mkdir(parents=True, exist_ok=True)
                p.write_bytes(("source fixture " + relative).encode())
                hashes[relative] = probe.digest(p)
            binaries = {}
            for name in ("nexus", "sentry"):
                p = root / name
                p.write_bytes(b"\x7fELFfixture-only-not-executed")
                p.chmod(0o700)
                binaries[name] = str(p)
            manifest = {"schema": 1, "build_id": "fixture", "source_files": hashes,
                        "binaries": {n: {"sha256": probe.digest(p)} for n, p in binaries.items()}}
            manifest_path = root / "manifest.json"
            manifest_path.write_text(json.dumps(manifest))
            observed = probe.validate_manifest(manifest_path, sources, binaries)
            self.assertEqual(observed["build_id"], "fixture")
            (sources / probe.REQUIRED_SOURCES[0]).write_text("modified")
            with self.assertRaisesRegex(AssertionError, "source hash mismatch"):
                probe.validate_manifest(manifest_path, sources, binaries)

    def test_missing_manifest_blocks(self):
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaises(probe.Blocked):
                probe.validate_manifest(Path(tmp) / "absent", tmp, {})

    def test_enrollment_is_parsed_as_data_never_sourced(self):
        fields = {"NEXUS_ADDR": "localhost:1234", "AUTH_TOKEN": "a" * 64, "GROUP": "isolated",
                  "ROLE": "member", "INVITE_UID": "nonce", "RECOVERY_INVITE": "ovps1.example.signature"}
        raw = "\n".join(k + "=" + json.dumps(v) for k, v in fields.items())
        self.assertEqual(probe.parse_enrollment(raw), fields)
        with self.assertRaises((ValueError, AssertionError)):
            probe.parse_enrollment(raw + '\nAUTH_TOKEN="replacement"')

    def test_optional_capabilities_are_not_pass(self):
        evidence = probe.Evidence({})
        for name in probe.REQUIRED_CHECKS:
            evidence.data["checks"][name] = {"status": "PASS"}
        result = evidence.finish()
        self.assertEqual(result["status"], "PASS")
        self.assertFalse(result["all_capabilities_exercised"])
        self.assertEqual(result["capabilities"]["physical_multi_host"]["status"], "BLOCKED")

    def test_supervisor_collects_actual_process_exit_and_bytes(self):
        if platform.system() != "Linux":
            self.fail("BLOCKED: process-group fixture requires the authorized Linux test peer")
        observed = probe.supervise([sys.executable, "-c", "print('bounded-real-process')"], 3)
        self.assertEqual(observed["returncode"], 0)
        self.assertEqual(observed["stdout"].strip(), b"bounded-real-process")
        self.assertFalse(observed["deadline_or_output_bound_hit"])
        self.assertTrue(observed["reaped"])

    def test_supervisor_terminates_actual_overdue_process(self):
        if platform.system() != "Linux":
            self.fail("BLOCKED: process-group fixture requires the authorized Linux test peer")
        observed = probe.supervise([sys.executable, "-c", "import time; time.sleep(60)"], 0.2)
        self.assertTrue(observed["deadline_or_output_bound_hit"])
        self.assertNotEqual(observed["returncode"], 0)
        self.assertTrue(observed["reaped"])


if __name__ == "__main__":
    unittest.main()
