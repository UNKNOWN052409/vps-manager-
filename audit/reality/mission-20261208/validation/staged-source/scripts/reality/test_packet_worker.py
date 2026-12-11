"""Evidence-contract regressions plus real Linux output/descendant stress checks."""
import copy
import ctypes
import json
import os
import subprocess
import sys
import time
import unittest
from unittest.mock import patch

from packet_worker import canonical_job_sha256, receipt_binding, run_packet


class PacketEvidenceTests(unittest.TestCase):
    def packet(self, command=None, **fields):
        return dict({"id": "fixture-job", "scope": "harness regression", "files": {},
                     "commands": [command or {"argv": ["fixture-command"]}]}, **fields)

    def invoke(self, packet=None, stdout="", stderr="", exit_code=0, error=None):
        event = {"exit_code": exit_code, "stdout": stdout, "stderr": stderr}
        if isinstance(error, subprocess.TimeoutExpired):
            event.update(exit_code=None, timed_out=True,
                         stdout=error.stdout.decode() if isinstance(error.stdout, bytes) else error.stdout,
                         stderr=error.stderr.decode() if isinstance(error.stderr, bytes) else error.stderr)
        elif error:
            raise error
        with patch("packet_worker.run_bounded_command", return_value=event) as child:
            result = run_packet(packet or self.packet(), emit=False)
        return result, child

    def go_output(self, action="pass", name="TestFixture"):
        return "\n".join(json.dumps(row) for row in [
            {"Action": "run", "Package": "fixture", "Test": name},
            {"Action": action, "Package": "fixture", "Test": name},
            {"Action": "pass", "Package": "fixture"},
        ]) + "\n"

    def test_canonical_digest_binds_contract_not_source_or_attempt(self):
        packet = self.packet(cohort_id="final03", attempt_id="a1")
        digest = canonical_job_sha256(packet)
        reordered = dict(reversed(list(packet.items())))
        reordered.update(files={"another": "Zml4dHVyZQ=="}, attempt_id="a2", job_sha256=digest)
        self.assertEqual(digest, canonical_job_sha256(reordered))
        self.assertEqual(receipt_binding(packet)["binding_status"], "bound")
        for field, value in [("expected_exit", 1), ("timeout_seconds", 1),
                             ("required_output", ["fixture"]), ("cwd", "elsewhere"),
                             ("min_tests", 1)]:
            changed = copy.deepcopy(packet)
            changed["commands"][0][field] = value
            with self.subTest(field=field):
                self.assertNotEqual(digest, canonical_job_sha256(changed))

    def test_legacy_packet_explicitly_unbound(self):
        result, _ = self.invoke()
        self.assertTrue(result["all_expected"])
        self.assertEqual(result["binding_status"], "legacy_unbound")
        self.assertIsNone(result["cohort_id"])
        self.assertIsNone(result["attempt_id"])
        self.assertEqual(result["job_sha256"], canonical_job_sha256(self.packet()))

    def test_bound_identity_is_preserved(self):
        packet = self.packet(cohort_id="final03", attempt_id="attempt-1")
        packet["job_sha256"] = canonical_job_sha256(packet)
        result, _ = self.invoke(packet)
        self.assertTrue(result["all_expected"])
        for key, value in receipt_binding(packet).items():
            self.assertEqual(result[key], value)

    def test_invalid_identity_or_digest_never_launches(self):
        for fields in [{"cohort_id": "only"}, {"attempt_id": "only"},
                       {"cohort_id": None, "attempt_id": None},
                       {"cohort_id": "bad space", "attempt_id": "a"},
                       {"job_sha256": "0" * 64}]:
            with self.subTest(fields=fields):
                result, child = self.invoke(self.packet(**fields))
                self.assertFalse(result["all_expected"])
                child.assert_not_called()

    def test_invalid_expected_exit_rejected_before_any_command(self):
        for value in [None, True, False, 0.0, "0"]:
            with self.subTest(value=value):
                packet = self.packet()
                packet["commands"].append({"argv": ["bad"], "expected_exit": value})
                result, child = self.invoke(packet)
                self.assertFalse(result["all_expected"])
                self.assertIn("expected_exit", result["setup_error"])
                child.assert_not_called()

    def test_timeout_never_matches_even_with_partial_success_output(self):
        result, _ = self.invoke(error=subprocess.TimeoutExpired(
            ["fixture-command"], 1, output=b"PASS", stderr=b"OK"))
        event = result["commands"][0]
        self.assertFalse(result["all_expected"])
        self.assertFalse(event["matches_expectation"])
        self.assertTrue(event["timed_out"])
        self.assertIsNone(event["exit_code"])
        self.assertEqual(event["cwd"], ".")

    def test_explicit_negative_control_is_preserved(self):
        packet = self.packet({"argv": ["fixture-command"], "expected_exit": 1,
                              "required_output": ["expected failure"]})
        result, _ = self.invoke(packet, stderr="expected failure", exit_code=1)
        self.assertTrue(result["all_expected"])
        result, _ = self.invoke(packet, stderr="expected failure", exit_code=True)
        self.assertFalse(result["all_expected"])

    def test_go_environment_forced_and_recorded(self):
        with patch.dict(os.environ, {"GOFLAGS": "-run=^NO_SUCH_TEST$", "GOMAXPROCS": "99"}):
            result, child = self.invoke()
        expected = {"GOFLAGS": "-p=2", "GOMAXPROCS": "2"}
        self.assertEqual(result["environment"], expected)
        self.assertEqual({key: child.call_args.kwargs["env"][key] for key in expected}, expected)

    def test_python_zero_suite_rejected_even_without_minimum(self):
        packet = self.packet({"argv": ["python3", "-m", "unittest", "discover"],
                              "required_output": ["OK"]})
        result, _ = self.invoke(packet, stderr="Ran 0 tests in 0.000s\n\nOK\n")
        self.assertFalse(result["all_expected"])
        self.assertEqual(result["commands"][0]["test_counts"]["tests_executed"], 0)

    def test_python_minimum_counts_executed_not_skipped(self):
        packet = self.packet({"argv": ["python3", "-m", "unittest"], "min_tests": 2})
        result, _ = self.invoke(packet, stderr="Ran 3 tests in 0.001s\n\nOK (skipped=1)\n")
        self.assertTrue(result["all_expected"])
        self.assertEqual(result["commands"][0]["test_counts"]["tests_executed"], 2)
        for output in ["Ran 2 tests in 0.001s\n\nOK (skipped=2)\n", "OK\n"]:
            with self.subTest(output=output):
                result, _ = self.invoke(packet, stderr=output)
                self.assertFalse(result["all_expected"])

    def test_counted_negative_control_can_match_nonzero_exit(self):
        packet = self.packet({"argv": ["python3", "-m", "unittest"],
                              "min_tests": 1, "expected_exit": 1})
        result, _ = self.invoke(packet, exit_code=1,
                               stderr="Ran 1 test in 0.001s\n\nFAILED (failures=1)\n")
        self.assertTrue(result["all_expected"])

    def test_go_json_counts_paired_non_skipped_tests(self):
        packet = self.packet({"argv": ["go", "test", "-json", "./..."], "min_tests": 1})
        result, _ = self.invoke(packet, stdout=self.go_output())
        self.assertTrue(result["all_expected"])
        self.assertEqual(result["commands"][0]["test_counts"]["tests_executed"], 1)
        for output in [self.go_output("skip"), "", "not json\n",
                       json.dumps({"Action": "pass", "Package": "fixture", "Test": "T"}),
                       json.dumps({"Action": "run", "Package": "fixture", "Test": "T"}),
                       json.dumps({"Action": "output", "Package": "fixture", "Output": "PASS"})]:
            with self.subTest(output=output):
                result, _ = self.invoke(packet, stdout=output)
                self.assertFalse(result["all_expected"])

    def test_go_repeated_test_names_do_not_inflate_minimum(self):
        packet = self.packet({"argv": ["go", "test", "-json"], "min_tests": 2})
        result, _ = self.invoke(packet, stdout=self.go_output() + self.go_output())
        self.assertFalse(result["all_expected"])
        self.assertEqual(result["commands"][0]["test_counts"]["tests_executed"], 1)

    def test_minimum_requires_valid_configuration_before_launch(self):
        for command in [{"argv": ["go", "test"], "min_tests": 1},
                        {"argv": ["fixture-command"], "min_tests": 1},
                        *[{"argv": ["python3", "-m", "unittest"], "min_tests": value}
                          for value in [None, True, 0, -1, "1"]]]:
            with self.subTest(command=command):
                result, child = self.invoke(self.packet(command))
                self.assertFalse(result["all_expected"])
                child.assert_not_called()

    def test_legacy_go_json_compile_negative_control_remains_compatible(self):
        packet = self.packet({"argv": ["go", "test", "-json"], "expected_exit": 1,
                              "required_output": ["fixture compile failure"]})
        result, _ = self.invoke(packet, exit_code=1, stdout=json.dumps(
            {"Action": "fail", "Package": "fixture"}) + "\n",
            stderr="fixture compile failure")
        self.assertTrue(result["all_expected"])

    def test_go_zero_suite_rejected_without_explicit_minimum(self):
        packet = self.packet({"argv": ["go", "test", "-json", "./..."]})
        for output in ["", json.dumps({"Action": "pass", "Package": "fixture"}) + "\n",
                       self.go_output("skip")]:
            with self.subTest(output=output):
                result, _ = self.invoke(packet, stdout=output)
                self.assertFalse(result["all_expected"])
        result, _ = self.invoke(packet, stdout=self.go_output())
        self.assertTrue(result["all_expected"])

    def test_go_plain_without_minimum_cannot_certify_a_suite(self):
        packet = self.packet({"argv": ["go", "test", "./..."]})
        result, _ = self.invoke(packet, stdout="ok fixture\n")
        self.assertFalse(result["all_expected"])

    def test_windows_go_test_compile_only_without_minimum_cannot_pass(self):
        for argv in [["env", "GOOS=windows", "go", "test", "-c", "."],
                     ["env", "GOOS=windows", "go", "test", "-json", "-c", "."]]:
            with self.subTest(argv=argv):
                result, _ = self.invoke(self.packet({"argv": argv}))
                self.assertFalse(result["all_expected"])

    def test_go_compile_negative_requires_diagnostic_when_minimum_omitted(self):
        packet = self.packet({"argv": ["go", "test", "-json"], "expected_exit": 1})
        result, _ = self.invoke(packet, exit_code=1, stdout=json.dumps(
            {"Action": "fail", "Package": "fixture"}) + "\n")
        self.assertFalse(result["all_expected"])

    def test_named_negative_test_requires_execution_with_explicit_minimum(self):
        packet = self.packet({"argv": ["go", "test", "-json"], "expected_exit": 1,
                              "min_tests": 1, "required_output": ["TestPreimage"]})
        result, _ = self.invoke(packet, exit_code=1,
                               stdout=self.go_output("fail", "TestPreimage"))
        self.assertTrue(result["all_expected"])
        result, _ = self.invoke(packet, exit_code=1,
                               stdout=json.dumps({"Action": "fail", "Package": "fixture"}) + "\n",
                               stderr="cannot compile TestPreimage")
        self.assertFalse(result["all_expected"])


@unittest.skipUnless(sys.platform == "linux", "real process ownership checks require Linux")
class PacketProcessBoundsTests(unittest.TestCase):
    def invoke(self, program, timeout=2, **spec):
        packet = {"id": "owned-command-fixture", "scope": "actual process-bound regression",
                  "files": {}, "commands": [{"argv": [sys.executable, "-c", program],
                                              "timeout_seconds": timeout, **spec}]}
        start = time.monotonic()
        result = run_packet(packet, emit=False)
        self.assertNotIn("setup_error", result)
        self.assertLess(time.monotonic() - start, timeout + 4)
        event = result["commands"][0]
        self.assertTrue(event["process_cleanup"]["leader_reaped"])
        self.assertTrue(event["process_cleanup"]["group_gone"])
        return result, event

    def assert_processes_gone(self, event):
        identities = json.loads(event["stdout"].splitlines()[0])
        for pid in (identities["parent"], identities["child"]):
            with self.assertRaises(ProcessLookupError):
                os.kill(pid, 0)
        with self.assertRaises(ProcessLookupError):
            os.killpg(identities["pgid"], 0)
        self.assertGreaterEqual(event["process_cleanup"]["adopted_reaped"], 1)

    def child_program(self, parent_exits=False, close_child_pipes=False):
        return ("import json,os,signal,subprocess,sys,time\n"
                "signal.signal(signal.SIGTERM,signal.SIG_IGN)\n"
                "child=subprocess.Popen([sys.executable,'-c',"
                "'import signal,time;signal.signal(signal.SIGTERM,signal.SIG_IGN);time.sleep(30)']"
                + (",stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL" if close_child_pipes else "")
                + ")\nprint(json.dumps({'parent':os.getpid(),'child':child.pid,'pgid':os.getpgrp()}),flush=True)\n"
                + ("" if parent_exits else "time.sleep(30)\n"))

    def test_real_success_captures_both_streams_and_forced_environment(self):
        program = ("import os,sys\nprint(os.environ['GOFLAGS'])\n"
                   "print(os.environ['GOMAXPROCS'],file=sys.stderr)\n")
        result, event = self.invoke(program)
        self.assertTrue(result["all_expected"])
        self.assertEqual(event["stdout"], "-p=2\n")
        self.assertEqual(event["stderr"], "2\n")
        self.assertEqual(event["captured_output_bytes"], 7)
        self.assertEqual(sum(event["observed_output_bytes"].values()), 7)
        self.assertTrue(event["output_complete"])

    def test_real_noisy_stdout_and_stderr_share_finite_byte_cap(self):
        program = ("import os\nwhile True:\n"
                   " os.write(1,b'x'*8192)\n os.write(2,b'y'*8192)\n")
        with patch("packet_worker.MAX_COMMAND_OUTPUT_BYTES", 65536):
            result, event = self.invoke(program, timeout=5)
        self.assertFalse(result["all_expected"])
        self.assertIsNone(event["exit_code"])
        self.assertTrue(event["output_limit_exceeded"])
        self.assertFalse(event["timed_out"])
        self.assertFalse(event["output_complete"])
        self.assertEqual(event["captured_output_bytes"], 65536)
        self.assertEqual(len(event["stdout"].encode()) + len(event["stderr"].encode()), 65536)
        self.assertGreater(sum(event["observed_output_bytes"].values()), 65536)

    def test_real_stderr_only_overflow_cannot_match_negative_control(self):
        program = ("import os,sys\nos.write(2,b'expected failure\\n')\n"
                   "os.write(2,b'z'*131072)\nsys.exit(1)\n")
        with patch("packet_worker.MAX_COMMAND_OUTPUT_BYTES", 65536):
            result, event = self.invoke(program, expected_exit=1,
                                        required_output=["expected failure"])
        self.assertFalse(result["all_expected"])
        self.assertTrue(event["output_limit_exceeded"])
        self.assertIsNone(event["exit_code"])

    def test_real_deadline_kills_and_reaps_owned_sigterm_ignoring_child(self):
        result, event = self.invoke(self.child_program(), timeout=0.5)
        self.assertFalse(result["all_expected"])
        self.assertTrue(event["timed_out"])
        self.assertIsNone(event["exit_code"])
        self.assert_processes_gone(event)

    def test_real_exited_parent_with_inherited_pipe_has_bounded_cleanup(self):
        result, event = self.invoke(self.child_program(parent_exits=True), timeout=0.5)
        self.assertFalse(result["all_expected"])
        self.assertTrue(event["timed_out"])
        self.assert_processes_gone(event)

    def test_real_success_also_reaps_background_child_with_closed_pipes(self):
        result, event = self.invoke(self.child_program(parent_exits=True, close_child_pipes=True))
        self.assertTrue(result["all_expected"])
        self.assertFalse(event["timed_out"])
        self.assert_processes_gone(event)

    def test_real_timeout_success_text_never_passes(self):
        result, event = self.invoke("import time\nprint('PASS',flush=True)\ntime.sleep(30)",
                                    timeout=0.25, required_output=["PASS"])
        self.assertFalse(result["all_expected"])
        self.assertTrue(event["timed_out"])
        self.assertIn("PASS", event["stdout"])
        self.assertIsNone(event["exit_code"])

    def test_real_command_restores_prior_subreaper_state(self):
        libc = ctypes.CDLL(None, use_errno=True)
        before, after = ctypes.c_int(), ctypes.c_int()
        self.assertEqual(libc.prctl(37, ctypes.byref(before), 0, 0, 0), 0)
        self.invoke("print('fixture')")
        self.assertEqual(libc.prctl(37, ctypes.byref(after), 0, 0, 0), 0)
        self.assertEqual(before.value, after.value)


class PacketConfigurationBoundsTests(unittest.TestCase):
    def test_invalid_deadline_rejects_before_launch(self):
        for timeout in (None, True, False, 0, -1, float("inf"), float("nan"), "1"):
            with self.subTest(timeout=timeout), patch("packet_worker.run_bounded_command") as child:
                packet = {"id": "bad-timeout", "scope": "fixture", "files": {},
                          "commands": [{"argv": ["fixture"], "timeout_seconds": timeout}]}
                result = run_packet(packet, emit=False)
                self.assertFalse(result["all_expected"])
                child.assert_not_called()


if __name__ == "__main__":
    unittest.main()
