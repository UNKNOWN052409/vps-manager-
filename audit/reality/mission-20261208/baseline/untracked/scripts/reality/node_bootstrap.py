"""Pinned Node runtime for isolated audit fixtures; never a production installer."""
import fcntl
import hashlib
import os
from pathlib import Path
import platform
import subprocess
import tarfile
import tempfile
import urllib.request

VERSION = "22.16.0"


def ensure_node():
    architecture = {"x86_64": "x64", "aarch64": "arm64"}[platform.machine()]
    name = f"node-v{VERSION}-linux-{architecture}"
    cache = Path.home() / ".cache" / ("codex-reality-" + name)
    cache.mkdir(parents=True, exist_ok=True)
    binary = cache / name / "bin/node"
    with (cache / "install.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if not binary.is_file():
            base = f"https://nodejs.org/dist/v{VERSION}/"
            filename = name + ".tar.xz"
            with urllib.request.urlopen(base + "SHASUMS256.txt", timeout=45) as response:
                checksums = response.read(65536).decode("ascii")
            expected = next((line.split()[0] for line in checksums.splitlines()
                             if len(line.split()) == 2 and line.split()[1] == filename), None)
            if expected is None or len(expected) != 64:
                raise RuntimeError("pinned Node archive not in official checksum metadata")
            with tempfile.TemporaryDirectory(prefix="install-", dir=cache) as temporary:
                root = Path(temporary)
                archive = root / filename
                digest = hashlib.sha256()
                size = 0
                with urllib.request.urlopen(base + filename, timeout=90) as response, archive.open("wb") as output:
                    while block := response.read(1024 * 1024):
                        size += len(block)
                        if size > 80 * 1024 * 1024:
                            raise ValueError("Node archive exceeds audit download bound")
                        digest.update(block)
                        output.write(block)
                if digest.hexdigest() != expected:
                    raise ValueError("Node archive checksum mismatch")
                with tarfile.open(archive) as source:
                    members = source.getmembers()
                    for member in members:
                        target = (root / member.name).resolve()
                        inside_runtime = member.name == name and member.isdir() or member.name.startswith(name + "/")
                        if not target.is_relative_to(root) or not inside_runtime:
                            raise ValueError("Node archive path escapes pinned runtime")
                        if not (member.isfile() or member.isdir() or member.issym()):
                            raise ValueError("unsupported Node archive entry")
                        if member.issym() and not (target.parent / member.linkname).resolve().is_relative_to(root / name):
                            raise ValueError("Node archive symlink escapes pinned runtime")
                    source.extractall(root, members=members, filter="data")
                (root / name).rename(cache / name)
                (cache / "archive.sha256").write_text(expected + "\n")
                (cache / "official-checksums.txt").write_text(checksums)
        actual_version = subprocess.check_output([str(binary), "--version"], text=True).strip()
        if actual_version != "v" + VERSION:
            raise RuntimeError("cached Node version differs from pinned fixture runtime")
    os.environ["PATH"] = str(binary.parent) + os.pathsep + os.environ["PATH"]
    return {"version": actual_version, "path": str(binary),
            "archive_sha256": (cache / "archive.sha256").read_text().strip(),
            "binary_sha256": hashlib.sha256(binary.read_bytes()).hexdigest(),
            "verification": "archive digest matched official TLS checksum metadata; signature not verified"}
