#!/usr/bin/env python3
"""Focused Linux-only contracts and one real rootless selected-job smoke test.

Run only on the head, never on the laptop. No application builds, downloads,
dependency writes or legacy authorization runner are performed.
"""
import argparse
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

sys.dont_write_bytecode = True
REPO = Path.cwd()
VALIDATOR = REPO / "scripts/reality/objective_validate.py"
EVIDENCE = None


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


@unittest.skipUnless(sys.platform == "linux", "Linux head validation only")
class Contracts(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.validator = load(VALIDATOR, "objective_validation_under_test")
        cls.runner = load(REPO / "scripts/reality/objective_run.py", "objective_runner_under_test")
        cls.probe = load(REPO / "scripts/reality/infrastructure_probe.py", "infrastructure_under_test")

    def test_required_canonical_source_binding_and_single_job(self):
        digest = "a" * 64
        good = {"source_manifest_sha256": digest, "expired_authorization": "2000-01-01",
                "jobs": [{"id": "chosen", "argv": ["/bin/true"], "timeout_seconds": 90},
                         {"id": "ignored", "argv": ["/bin/false"]}]}
        pinned = self.validator.selected_plan(good, "chosen", digest, 15, 1024)
        self.assertEqual(pinned["source_manifest_sha256"], pinned["source_sha256"])
        self.assertEqual(len(pinned["jobs"]), 1)
        self.assertEqual(pinned["jobs"][0]["timeout_seconds"], 15)
        self.assertEqual(pinned["jobs"][0]["output_limit_bytes"], 1024)
        self.assertNotIn("expired_authorization", pinned)
        for plan in ({"jobs": good["jobs"]}, {**good, "source_sha256": "b" * 64},
                     {**good, "source_manifest_sha256": "b" * 64},
                     {**good, "jobs": [good["jobs"][0]] * 2},
                     {**good, "jobs": [{"id": "chosen", "cwd": "../escape", "argv": ["true"]}]}):
            with self.subTest(plan=plan), self.assertRaises(ValueError):
                self.validator.selected_plan(plan, "chosen", digest, 15, 1024)

    def test_strict_probe_requires_all_checks_and_real_log_outputs(self):
        with tempfile.TemporaryDirectory() as directory:
            evidence = Path(directory) / "probe.json"
            logs = Path(str(evidence) + ".logs")
            logs.mkdir()
            events = []
            for process in ("nexus", "sentry-one", "sentry-two"):
                streams = {}
                for stream in ("stdout", "stderr"):
                    relative = process + "." + stream + ".log"
                    data = (process + "\n").encode()
                    (logs / relative).write_bytes(data)
                    streams[stream] = {"path": relative, "bytes": len(data),
                                       "sha256": hashlib.sha256(data).hexdigest()}
                events.append({"event": "process_logs_persisted", "phase": "before_process_cleanup",
                               "streams": streams})
            result = {"status": "PASS", "exit_code": 0, "required_checks_passed": True,
                      "temporary_state_removed": True, "events": events,
                      "processes": [{"group_gone": True}] * 3,
                      "checks": {name: {"status": "PASS"} for name in self.probe.REQUIRED_CHECKS}}
            evidence.write_text(json.dumps(result))
            self.assertEqual(self.validator.strict_probe_result(evidence, self.probe)["passed"], 21)
            (logs / "nexus.stdout.log").unlink()
            with self.assertRaises(ValueError):
                self.validator.strict_probe_result(evidence, self.probe)
            result["checks"].pop(next(iter(result["checks"])))
            evidence.write_text(json.dumps(result))
            with self.assertRaises(ValueError):
                self.validator.strict_probe_result(evidence, self.probe)

    def test_raw_output_bound_and_cleanup(self):
        with tempfile.TemporaryDirectory() as directory:
            result = self.validator.supervise(
                [sys.executable, "-c", "import os,time; os.write(1,b'x'*8192); time.sleep(5)"],
                {"seconds": 2, "output_limit": 1024, "env": {"PATH": "/usr/bin:/bin"}},
                Path(directory), ())
            self.assertTrue(result["output_overflow"])
            self.assertTrue(result["namespace_launcher_reaped"])
            self.assertTrue(result["pipes_reaped"])
            raw = result["log_snapshots"]["after_process_reap"]["stdout"]
            self.assertEqual(raw["bytes"], 1024)
            self.assertTrue(raw["truncated"])

    def test_real_rootless_selected_job(self):
        self.assertIsNotNone(EVIDENCE, "--evidence-root is required for the real sandbox test")
        EVIDENCE.mkdir(parents=True)
        source = EVIDENCE / "private-source-parent" / "source"
        source.mkdir(parents=True)
        source.parent.chmod(0o700)  # Exercise canonical staging across inaccessible ancestors.
        script = source / "check.py"
        script.write_text('''import errno,json,os,pathlib
status=dict(line.split(":",1) for line in pathlib.Path("/proc/self/status").read_text().splitlines() if ":" in line)
assert os.getresuid()==(65534,65534,65534) and os.getresgid()==(65534,65534,65534)
assert not os.getgroups() and all(int(status[k],16)==0 for k in ("CapEff","CapPrm","CapInh","CapAmb","CapBnd"))
assert int(status["NoNewPrivs"])==1 and 1<=len(os.sched_getaffinity(0))<=2
assert "OBJECTIVE_EXPIRED_AUTHORIZATION" not in os.environ
for mount in ("/source","/toolchain","/gomod"):
    try:
        pathlib.Path(mount,"forbidden-write").write_text("x")
    except OSError as error:
        assert error.errno==errno.EROFS,(mount,error)
    else:
        raise AssertionError("read-only mount accepted a write")
interfaces=[line.split(":",1)[0].strip() for line in pathlib.Path("/proc/net/dev").read_text().splitlines()[2:]]
assert interfaces==["lo"]
observed={"uid":os.getuid(),"cpus":sorted(os.sched_getaffinity(0)),"interfaces":interfaces,"cgroup":pathlib.Path("/proc/self/cgroup").read_text()}
pathlib.Path("/work/result/security.json").write_text(json.dumps(observed))
print(json.dumps(observed),flush=True)
''')
        digest = self.runner.manifest(source)["sha256"]
        plan = EVIDENCE / "selected-plan.json"
        plan.write_text(json.dumps({"source_manifest_sha256": digest,
            "expired_authorization": "2000-01-01", "jobs": [
                {"id": "security-smoke", "argv": [sys.executable, "/source/check.py"],
                 "required_outputs": ["result/security.json"], "timeout_seconds": 10},
                {"id": "not-selected", "argv": ["/bin/false"]}]}))
        command = [sys.executable, str(VALIDATOR), "job", "--source-root", str(source),
                   "--plan", str(plan), "--job", "security-smoke", "--source-manifest-sha256", digest,
                   "--objective-run", str(REPO / "scripts/reality/objective_run.py"),
                   "--infrastructure-probe", str(REPO / "scripts/reality/infrastructure_probe.py"),
                   "--toolchain-root", "/tmp/fabric-audit-tools/go",
                   "--gomod-cache", "/tmp/session25-modules-20261208", "--uid", "65534", "--gid", "65534",
                   "--deadline", "15", "--output", str(EVIDENCE / "smoke")]
        completed = subprocess.run(command, stdin=subprocess.DEVNULL, capture_output=True, timeout=60,
                                   env={**os.environ, "OBJECTIVE_EXPIRED_AUTHORIZATION": "2000-01-01"})
        (EVIDENCE / "smoke-cli.stdout.log").write_bytes(completed.stdout)
        (EVIDENCE / "smoke-cli.stderr.log").write_bytes(completed.stderr)
        (EVIDENCE / "smoke-cli.json").write_text(json.dumps({"argv": command, "exit_code": completed.returncode}))
        receipt = json.loads((EVIDENCE / "smoke/receipt.json").read_text())
        if completed.returncode == 3:
            raw_path = EVIDENCE / "smoke/jobs/security-smoke/logs/after_process_reap/stderr.log"
            raw = raw_path.read_text() if raw_path.is_file() else ""
            # Only an explicit kernel namespace denial is an acceptable blocked environment.
            if "bwrap:" in raw and any(reason in raw.lower() for reason in
                    ("operation not permitted", "no permissions to create", "not supported")):
                self.skipTest("head kernel denied rootless namespaces; BLOCKED evidence preserved")
        self.assertEqual(completed.returncode, 0, json.dumps({
            "status": receipt["status"], "error": receipt.get("error"),
            "jobs": [{"status": j["status"], "error": j.get("error"),
                      "worker": j.get("worker")} for j in receipt.get("jobs", [])]})[:12000])
        self.assertEqual(receipt["status"], "PASS")
        self.assertTrue(receipt["source_unchanged"])
        self.assertEqual(receipt["source_manifest_sha256"], digest)
        self.assertEqual(receipt["helpers"]["objective_probe.py"]["sha256_before"],
                         self.validator.sha_file(REPO / "scripts/reality/objective_probe.py"))
        self.assertEqual(len(receipt["jobs"]), 1)
        job = receipt["jobs"][0]
        self.assertEqual(job["supervisor"]["launcher_proof"]["uids"], [65534] * 3)
        self.assertEqual(job["supervisor"]["worker_proof"]["CapBnd"], 0)
        self.assertTrue(all(item["statvfs_readonly"] for item in job["supervisor"]["worker_proof"]["mounts"]))
        self.assertTrue((EVIDENCE / "smoke/jobs/security-smoke/work/result/security.json").is_file())


if __name__ == "__main__":
    arguments = argparse.ArgumentParser()
    arguments.add_argument("--source-root", type=Path, required=True)
    arguments.add_argument("--validator", type=Path, required=True)
    arguments.add_argument("--evidence-root", type=Path, required=True)
    options = arguments.parse_args()
    REPO, VALIDATOR, EVIDENCE = options.source_root, options.validator, options.evidence_root
    if sys.platform != "linux":
        raise SystemExit("Linux head required; do not run on laptop")
    os.sched_setaffinity(0, sorted(os.sched_getaffinity(0))[:2])
    unittest.main(argv=[sys.argv[0]], verbosity=2)
