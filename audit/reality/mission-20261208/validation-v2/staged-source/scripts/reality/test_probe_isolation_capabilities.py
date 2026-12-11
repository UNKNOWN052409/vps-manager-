"""Unit/model and real listener-free subprocess contracts; run only via ms-offload.

No tests here establish node04 availability or application isolation by themselves.
Namespace result fixtures are models. Supervisor tests use real local subprocesses
on the authorized Linux peer, without sockets, downloads or privileged operations.
"""

import errno
import importlib.util
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock


SPEC = importlib.util.spec_from_file_location("isolation_capabilities", Path(__file__).with_name("probe_isolation_capabilities.py"))
probe = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(probe)
NONCE = "a" * 32


def observed(inode=100, readonly=None):
    return {"schema": 1, "nonce": NONCE,
            "namespaces": {name: {"device": 4, "inode": inode + index} for index, name in enumerate(probe.NAMES)},
            "interfaces": ["lo"], "uid": 1000, "euid": 1000,
            "status": {"CapEff": 0, "CapPrm": 0, "NoNewPrivs": 0, "Seccomp": 2},
            "readonly_packet": readonly}


def trial_result(data=None):
    return {"exit_code": 0, "direct_child_reaped": True, "timeout": False,
            "output_bound_hit": False, "forced_group_kill": False, "seconds": 0.01,
            "stdout": json.dumps(data or observed(200, True)).encode(), "stderr_bytes_retained": 0,
            "stderr_sha256": "e" * 64, "stderr_reason": "UNRESOLVED"}


class ObservationContracts(unittest.TestCase):
    def test_distinct_namespaces_are_prerequisites_not_listener_authorization(self):
        result = probe.validate_observation(observed(200, True), observed(), NONCE)
        self.assertTrue(result["bwrap_prerequisites_observed"])
        self.assertTrue(all(result["namespace_changed"].values()))

    def test_each_parent_namespace_alias_blocks_prerequisites(self):
        for name in probe.NAMES:
            with self.subTest(namespace=name):
                child = observed(200, True)
                child["namespaces"][name] = observed()["namespaces"][name]
                self.assertFalse(probe.validate_observation(child, observed(), NONCE)["namespace_prerequisites_observed"])

    def test_non_loopback_interface_blocks(self):
        for interfaces in (["lo", "eth0"], ["eth0"], ["lo", "lo"]):
            child = observed(200, True)
            child["interfaces"] = interfaces
            self.assertFalse(probe.validate_observation(child, observed(), NONCE)["namespace_prerequisites_observed"])

    def test_capabilities_and_readonly_are_independently_required(self):
        for cap, readonly in ((1, True), (None, True), (0, False), (0, None)):
            with self.subTest(cap=cap, readonly=readonly):
                child = observed(200, readonly)
                child["status"]["CapEff"] = cap
                result = probe.validate_observation(child, observed(), NONCE)
                self.assertTrue(result["namespace_prerequisites_observed"])
                self.assertFalse(result["bwrap_prerequisites_observed"])

    def test_retained_permitted_capabilities_never_qualify(self):
        for permitted in (1, None):
            child = observed(200, True)
            child["status"]["CapPrm"] = permitted
            result = probe.validate_observation(child, observed(), NONCE)
            self.assertTrue(result["zero_effective_capabilities"])
            self.assertFalse(result["zero_permitted_capabilities"])
            self.assertFalse(result["bwrap_prerequisites_observed"])

    def test_forged_nonce_schema_unknown_fields_and_bool_scalars_rejected(self):
        mutations = [lambda x: x.update(nonce="b" * 32), lambda x: x.update(schema=True),
                     lambda x: x.update(extra="secret"), lambda x: x.update(uid=True),
                     lambda x: x["namespaces"]["net"].update(inode=True),
                     lambda x: x["namespaces"]["net"].update(device=-1),
                     lambda x: x["status"].update(CapEff=False),
                     lambda x: x["status"].update(NoNewPrivs=2),
                     lambda x: x["status"].update(Seccomp=3), lambda x: x.update(readonly_packet=1)]
        for change in mutations:
            child = observed(200, True)
            change(child)
            with self.assertRaises(ValueError):
                probe.validate_observation(child, observed(), NONCE)

    def test_missing_or_extra_namespace_never_qualifies(self):
        for change in (lambda x: x["namespaces"].pop("net"),
                       lambda x: x["namespaces"].update(extra={"device": 4, "inode": 400})):
            child = observed(200, True)
            change(child)
            with self.assertRaises(ValueError):
                probe.validate_observation(child, observed(), NONCE)

    def test_nonzero_exit_timeout_overflow_and_unreaped_child_cannot_pass(self):
        for field, value in (("exit_code", 1), ("timeout", True), ("output_bound_hit", True),
                             ("forced_group_kill", True), ("direct_child_reaped", False)):
            result = trial_result()
            result[field] = value
            assessment = probe.assess("bwrap", result, observed(), NONCE)
            self.assertEqual(assessment["status"], "BLOCKED")
            self.assertFalse(assessment["bwrap_prerequisites_observed"])

    def test_malformed_or_missing_child_evidence_fails_closed(self):
        for raw in (b"", b"PASS", b"{}", b"[]", b"null", b"\xff"):
            result = trial_result()
            result["stdout"] = raw
            self.assertEqual(probe.assess("bwrap", result, observed(), NONCE)["status"], "BLOCKED")

    def test_unshare_never_claims_bwrap_gate_parity(self):
        result = probe.assess("unshare", trial_result(), observed(), NONCE)
        self.assertEqual(result["status"], "NAMESPACE_PREREQUISITES_ONLY")
        self.assertFalse(result["bwrap_prerequisites_observed"])


class CommandContracts(unittest.TestCase):
    def test_unshare_has_user_net_pid_mount_fork_and_child_cleanup(self):
        argv = probe.namespace_argv("unshare", "/usr/bin/unshare", "/usr/bin/python3", NONCE, "/unused")
        for flag in ("--user", "--map-root-user", "--net", "--pid", "--fork", "--kill-child=KILL", "--mount", "--mount-proc"):
            self.assertIn(flag, argv)
        self.assertIn("-I", argv)
        self.assertNotIn("shell", argv)

    def test_bwrap_command_keeps_no_network_mount_and_capability_bypass(self):
        argv = probe.namespace_argv("bwrap", "/staged/bwrap", "/usr/bin/python3", NONCE, "/tmp/empty-packet")
        for flag in ("--unshare-user", "--unshare-net", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--die-with-parent", "--clearenv"):
            self.assertIn(flag, argv)
        self.assertEqual(argv[argv.index("--cap-drop") + 1], "ALL")
        self.assertIn(["--ro-bind", "/tmp/empty-packet", "/packet"], [argv[i:i + 3] for i in range(len(argv) - 2)])
        self.assertNotIn("--share-net", argv)
        self.assertNotIn("--bind", argv)

    def test_unknown_helper_rejected(self):
        with self.assertRaises(ValueError):
            probe.namespace_argv("sudo", "sudo", sys.executable, NONCE, "/unused")

    def test_bounded_reads_reject_oversized_input(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / "fixture"
            path.write_bytes(b"a" * 10)
            self.assertEqual(probe.bounded_read(path, 10), b"a" * 10)
            with self.assertRaises(ValueError):
                probe.bounded_read(path, 9)

    def test_missing_helper_is_blocked_without_execution(self):
        with mock.patch.object(probe.shutil, "which", return_value=None):
            self.assertEqual(probe.tool_info("bwrap"), {"available": False, "reason": "NOT_FOUND"})

    @unittest.skipUnless(sys.platform == "linux", "Linux tool metadata contract")
    def test_setuid_setgid_and_shared_writable_helpers_rejected(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / "bwrap"
            path.write_bytes(b"fixture never executed")
            for mode in (0o4755, 0o2755, 0o775, 0o757):
                path.chmod(mode)
                self.assertFalse(probe.tool_info("bwrap", str(path))["available"])

    @unittest.skipUnless(sys.platform == "linux", "Linux xattr contract")
    def test_file_capability_or_unavailable_check_rejected(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / "bwrap"
            path.write_bytes(b"fixture never executed")
            path.chmod(0o700)
            with mock.patch.object(probe.os, "getxattr", return_value=b"capabilities"):
                self.assertFalse(probe.tool_info("bwrap", str(path))["available"])
            with mock.patch.object(probe.os, "getxattr", side_effect=PermissionError(errno.EACCES, "no")):
                self.assertFalse(probe.tool_info("bwrap", str(path))["available"])


class CollectionContracts(unittest.TestCase):
    def model_collection(self, available, directory=None):
        """Model namespace evidence only; no helper or namespace is executed here."""
        def helper(kind, explicit=None):
            return ({"available": True, "path": "/modeled/" + kind, "sha256": "a" * 64}
                    if kind in available else {"available": False, "reason": "NOT_FOUND"})

        def run(argv):
            child = observed(200, True if argv[-1] == "packet" else None)
            child["nonce"] = argv[-2]
            return trial_result(child)

        with mock.patch.object(probe.platform, "system", return_value="Linux"), mock.patch.object(probe, "observation", return_value=observed()), mock.patch.object(probe, "bounded_read", return_value=b"1"), mock.patch.object(probe, "tool_info", side_effect=helper), mock.patch.object(probe, "supervise", side_effect=run) as runner:
            if directory is None:
                result = probe.collect()
            else:
                with mock.patch.object(probe.tempfile, "TemporaryDirectory") as temporary:
                    temporary.return_value.__enter__.return_value = directory
                    result = probe.collect()
            calls = runner.call_count
        return result, calls

    def test_modeled_bwrap_success_keeps_listener_gate_closed_and_ownership_unknown(self):
        result, calls = self.model_collection({"bwrap", "unshare"})
        self.assertEqual(calls, 2)
        self.assertEqual(result["status"], "BWRAP_PREREQUISITES_OBSERVED")
        self.assertTrue(result["temporary_state_removed"])
        self.assertFalse(result["application_listener_authorized"])
        self.assertTrue(result["application_gate_unchanged"])
        self.assertEqual(result["physical_ownership"], "UNKNOWN")
        self.assertNotIn("physical_host_count", result)

    def test_modeled_unshare_success_is_only_namespace_prerequisites(self):
        result, calls = self.model_collection({"unshare"})
        self.assertEqual(calls, 1)
        self.assertEqual(result["status"], "NAMESPACE_PREREQUISITES_ONLY")
        self.assertFalse(result["application_listener_authorized"])
        self.assertFalse(any(row.get("bwrap_prerequisites_observed") for row in result["trials"]))

    def test_modeled_incomplete_temporary_cleanup_blocks_qualification(self):
        with tempfile.TemporaryDirectory() as directory:
            result, calls = self.model_collection({"bwrap"}, directory)
        self.assertEqual(calls, 1)
        self.assertFalse(result["temporary_state_removed"])
        self.assertEqual(result["status"], "BLOCKED")
        self.assertEqual(result["reason"], "TEMPORARY_CLEANUP_UNCONFIRMED")
        self.assertFalse(result["application_listener_authorized"])

    def test_non_linux_never_launches_subprocess(self):
        with mock.patch.object(probe.platform, "system", return_value="Windows"), mock.patch.object(probe, "supervise") as runner:
            result = probe.collect()
        runner.assert_not_called()
        self.assertEqual(result["status"], "BLOCKED")
        self.assertFalse(result["application_listener_authorized"])
        self.assertEqual(result["physical_ownership"], "UNKNOWN")

    def test_root_or_privileged_caller_never_launches_helper(self):
        for field, value in (("euid", 0), ("uid", 0), ("CapEff", 1), ("CapPrm", 1), ("CapEff", None)):
            parent = observed()
            (parent["status"] if field.startswith("Cap") else parent)[field] = value
            with mock.patch.object(probe.platform, "system", return_value="Linux"), mock.patch.object(probe, "observation", return_value=parent), mock.patch.object(probe, "tool_info") as tools:
                result = probe.collect()
            tools.assert_not_called()
            self.assertEqual(result["reason"], "NONPRIVILEGED_CALLER_REQUIRED")

    def test_enabled_sysctl_or_missing_helpers_never_qualifies(self):
        with mock.patch.object(probe.platform, "system", return_value="Linux"), mock.patch.object(probe, "observation", return_value=observed()), mock.patch.object(probe, "bounded_read", return_value=b"1"), mock.patch.object(probe, "tool_info", return_value={"available": False, "reason": "NOT_FOUND"}):
            result = probe.collect()
        self.assertEqual(result["status"], "BLOCKED")
        self.assertTrue(result["temporary_state_removed"])
        self.assertTrue(all(row["status"] == "BLOCKED" for row in result["trials"]))
        self.assertFalse(result["installs_performed"])


@unittest.skipUnless(sys.platform == "linux", "Real process-group fixtures require the authorized Linux peer")
class RealSupervisorContracts(unittest.TestCase):
    def test_actual_child_output_and_exit_are_observed(self):
        result = probe.supervise([sys.executable, "-I", "-c", "print('bounded-real-child')"], 2)
        self.assertEqual(result["stdout"], b"bounded-real-child\n")
        self.assertEqual(result["exit_code"], 0)
        self.assertTrue(result["direct_child_reaped"])
        self.assertFalse(result["forced_group_kill"])

    def test_actual_overdue_child_is_killed_and_reaped(self):
        result = probe.supervise([sys.executable, "-I", "-c", "import time;time.sleep(30)"], 0.1)
        self.assertTrue(result["timeout"])
        self.assertTrue(result["forced_group_kill"])
        self.assertTrue(result["direct_child_reaped"])
        self.assertNotEqual(result["exit_code"], 0)
        self.assertLess(result["seconds"], 2)

    def test_actual_stdout_and_stderr_floods_are_bounded_and_reaped(self):
        for fd in (1, 2):
            with self.subTest(fd=fd):
                result = probe.supervise([sys.executable, "-I", "-c", "import os,time;os.write(%d,b'x'*1000000);time.sleep(30)" % fd], 2, 1024)
                self.assertTrue(result["output_bound_hit"])
                self.assertTrue(result["direct_child_reaped"])
                self.assertLessEqual(len(result["stdout"]), 1024)
                self.assertLessEqual(result["stderr_bytes_retained"], 1024)
                self.assertNotIn("stderr", result)

    def test_stderr_permission_classification_without_raw_error_disclosure(self):
        result = probe.supervise([sys.executable, "-I", "-c", "import sys;sys.stderr.write('Operation not permitted secret-fixture');sys.exit(1)"], 2)
        self.assertEqual(result["stderr_reason"], "EPERM")
        self.assertNotIn("secret-fixture", json.dumps({k: v for k, v in result.items() if k != "stdout"}))


if __name__ == "__main__":
    unittest.main()
