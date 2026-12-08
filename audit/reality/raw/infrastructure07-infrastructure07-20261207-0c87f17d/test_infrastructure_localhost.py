#!/usr/bin/env python3
"""Listener-free regression for the production infrastructure sandbox builder.

Run as an existing unprivileged Linux account, with a supplied bubblewrap.
The old helper is replayable through --probe; no application binaries are used.
"""
import argparse
import errno
import importlib.util
import ipaddress
import json
import os
from pathlib import Path
import platform
import shutil
import socket
import sys
import tempfile


def load(path):
    spec = importlib.util.spec_from_file_location("infrastructure_under_test", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def worker(metadata_path):
    metadata = json.loads(Path(metadata_path).read_text())
    probe = load("/packet/under_test.py")
    result = {"schema": 1, "checks": {}, "application_launches": 0}
    def check(name, operation):
        try:
            result["checks"][name] = {"status": "PASS", "observed": operation()}
        except Exception as exc:
            result["checks"][name] = {"status": "FAIL", "exception": type(exc).__name__, "reason": str(exc)[:1000]}
    check("isolation", lambda: probe.isolation(metadata))
    if result["checks"]["isolation"]["status"] != "PASS":
        result.update(status="FAIL", exit_code=1)
        print(json.dumps(result), flush=True)
        return 1
    def local_names():
        observed, cases = set(), 0
        for family in (socket.AF_INET, socket.AF_INET6, socket.AF_UNSPEC):
            for kind in (socket.SOCK_STREAM, socket.SOCK_DGRAM):
                for port in (0, 1, 65535):
                    try:
                        rows = socket.getaddrinfo("localhost", port, family, kind)
                    except socket.gaierror as exc:
                        raise AssertionError("isolated localhost resolution failed: %s" % exc) from exc
                    assert rows, "localhost returned no addresses"
                    for row in rows:
                        address = ipaddress.ip_address(row[4][0])
                        assert address.is_loopback, "localhost resolved outside loopback"
                        assert row[4][1] == port, "service port changed"
                        observed.add(str(address))
                    cases += 1
        assert observed == {"127.0.0.1", "::1"}, "both loopback families must resolve"
        return {"cases": cases, "addresses": sorted(observed)}
    check("localhost_resolution", local_names)
    def outward_route():
        attempts = []
        for family, target in ((socket.AF_INET, "198.51.100.1"), (socket.AF_INET6, "2001:db8::1")):
            with socket.socket(family, socket.SOCK_DGRAM) as sock:
                sock.settimeout(0.5)
                try:
                    sock.connect((target, 9))  # Route selection only: no send/listen.
                except OSError as exc:
                    assert exc.errno in (errno.ENETUNREACH, errno.EHOSTUNREACH), "unexpected outward-route failure: %s" % exc
                    attempts.append({"family": family, "errno": exc.errno})
                else:
                    raise AssertionError("sandbox accepted a non-loopback outward route")
        assert len(attempts) == 2
        return {"attempts": attempts, "packets_sent": 0, "listeners": 0}
    check("no_outward_route", outward_route)
    def files_only():
        assert Path("/etc/hosts").read_text() == "127.0.0.1 localhost\n::1 localhost\n"
        assert Path("/etc/nsswitch.conf").read_text() == "hosts: files\n"
        assert not Path("/etc/resolv.conf").exists(), "sandbox unexpectedly supplied a DNS resolver"
        for filename in ("/etc/hosts", "/etc/nsswitch.conf"):
            try:
                with open(filename, "a") as stream:
                    stream.write("forbidden")
            except OSError:
                pass
            else:
                raise AssertionError("sandbox name service input is writable")
        try:
            socket.getaddrinfo("probe-outside.invalid", 9, socket.AF_UNSPEC, socket.SOCK_STREAM)
        except socket.gaierror as exc:
            assert exc.errno == socket.EAI_NONAME, "unknown name did not fail through files-only NSS"
        else:
            raise AssertionError("unknown non-loopback name unexpectedly resolved")
        return {"hosts_read_only": True, "nss_files_only": True, "unknown_name_rejected": True, "resolver_supplied": False}
    check("files_only_read_only_names", files_only)
    def http_rejection():
        from unittest.mock import patch
        class Reply:
            status = 403
            def read(self, limit):
                return b"request blocked by DDoS protection\n"
            def getheaders(self):
                return [("X-DDoS-Status", "blocked"), ("Content-Type", "text/plain")]
            def getheader(self, name, default=None):
                return dict(self.getheaders()).get(name, default)
        class Connection:
            closed = False
            def request(self, *args, **kwargs):
                pass
            def getresponse(self):
                return reply
            def close(self):
                self.closed = True
        class Events:
            def __init__(self):
                self.rows = []
            def event(self, kind, **fields):
                self.rows.append({"event": kind, **fields})
        api = object.__new__(probe.API)
        api.port, api.token, api.context, api.evidence = 1, "fixture-only", None, Events()
        reply, connection = Reply(), Connection()
        with patch.object(probe.http.client, "HTTPSConnection", return_value=connection):
            status, body, headers = api.request("/internal/nodes")
            assert status == 403 and body == {"error": "non-JSON HTTP response", "status": 403}, "HTTP rejection was masked"
            assert headers["X-DDoS-Status"] == "blocked" and api.evidence.rows[-1]["ddos_status"] == "blocked"
            assert connection.closed, "HTTP error connection leaked"
            status, raw, _ = api.request("/internal/nodes", raw=True)
            assert status == 403 and raw == "request blocked by DDoS protection\n", "raw response contract changed"
            reply.status = 200
            try:
                api.request("/internal/nodes")
            except ValueError:
                pass
            else:
                raise AssertionError("malformed success JSON was accepted")
            reply.read = lambda limit: b'{"ok": true}'
            status, body, _ = api.request("/health")
            assert status == 200 and body == {"ok": True}, "valid JSON success changed"
        return {"cases": 4, "real_http_requests": 0, "error_status_preserved": True, "success_json_still_required": True}
    check("http_error_reporting", http_rejection)
    code = 0 if all(c["status"] == "PASS" for c in result["checks"].values()) else 1
    result.update(status="PASS" if code == 0 else "FAIL", exit_code=code)
    print(json.dumps(result), flush=True)
    return code


def run(args):
    assert platform.system() == "Linux" and os.geteuid() != 0, "existing unprivileged Linux identity required"
    status = Path("/proc/self/status").read_text()
    fields = dict(line.split(":", 1) for line in status.splitlines() if ":" in line)
    assert not os.getgroups() and int(fields["CapEff"], 16) == 0 and int(fields["CapPrm"], 16) == 0, "empty groups and zero caps required"
    probe_path = Path(args.probe).resolve()
    probe = load(probe_path)
    result = {"schema": 1, "helper_sha256": probe.digest(probe_path), "application_launches": 0}
    with tempfile.TemporaryDirectory(prefix="omega-localhost-") as directory:
        temp = Path(directory)
        temp.chmod(0o700)
        packet, work = temp / "packet", temp / "work"
        packet.mkdir(mode=0o700)
        work.mkdir(mode=0o700)
        shutil.copyfile(probe_path, packet / "under_test.py")
        shutil.copyfile(__file__, packet / "probe.py")
        metadata = {"parent_netns": os.readlink("/proc/self/ns/net"), "parent_pidns": os.readlink("/proc/self/ns/pid")}
        (packet / "metadata.json").write_text(json.dumps(metadata))
        observed = probe.supervise(probe.sandbox_command(args.bwrap, packet, work), 15)
        assert not observed["deadline_or_output_bound_hit"] and not observed["output_overflow"], "focused sandbox exceeded bounds"
        result.update(json.loads(observed["stdout"]))
        assert observed["returncode"] == result["exit_code"], "worker exit/evidence mismatch"
        result["supervisor"] = {k: v for k, v in observed.items() if k not in ("stdout", "stderr")}
        result["supervisor"]["stderr_sha256"] = __import__("hashlib").sha256(observed["stderr"]).hexdigest()
    result["temporary_state_removed"] = not temp.exists()
    assert result["temporary_state_removed"] and result["supervisor"]["reaped"], "focused sandbox cleanup failed"
    with open(args.output, "x", encoding="utf-8") as stream:
        json.dump(result, stream, indent=2, sort_keys=True)
        stream.write("\n")
    print(json.dumps({"status": result["status"], "output": args.output, "exit_code": result["exit_code"]}), flush=True)
    return result["exit_code"]


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--probe")
    parser.add_argument("--bwrap")
    parser.add_argument("--output")
    parser.add_argument("--_worker")
    args = parser.parse_args()
    sys.exit(worker(args._worker) if args._worker else run(args))
