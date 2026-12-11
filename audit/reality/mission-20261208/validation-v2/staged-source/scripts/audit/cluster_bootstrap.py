import fcntl
import hashlib
import json
import os
import pathlib
import platform
import shutil
import subprocess
import tarfile
import tempfile
import urllib.request


def file_sha256(stream):
    digest = hashlib.sha256()
    for block in iter(lambda: stream.read(1024 * 1024), b""):
        digest.update(block)
    return digest.hexdigest()


def extract_archive(archive, directory):
    """Extract regular toolchain files without requiring Python 3.11+ APIs."""
    directory = pathlib.Path(directory).resolve()
    members = archive.getmembers()
    for member in members:
        target = (directory / member.name).resolve()
        if not target.is_relative_to(directory) or not (member.isdir() or member.isfile()):
            raise ValueError("unsupported archive entry: " + member.name)
    for member in members:
        target = directory / member.name
        if member.isdir():
            target.mkdir(parents=True, exist_ok=True)
        else:
            target.parent.mkdir(parents=True, exist_ok=True)
            with archive.extractfile(member) as source, target.open("wb") as output:
                shutil.copyfileobj(source, output)
            target.chmod(member.mode & 0o777)


def ensure_go():
    version = pathlib.Path("go.work").read_text().splitlines()[0].split()[1]
    root = pathlib.Path.home() / ".cache" / ("codex-go-" + version)
    exe = root / "go" / "bin" / "go"
    root.mkdir(parents=True, exist_ok=True)
    # A second batch task must not observe a partly extracted toolchain.
    with (root / "install.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        complete = exe.exists() and (root / "go/src/crypto/tls/tls.go").exists()
        if not complete:
            arch = {"x86_64": "amd64", "aarch64": "arm64"}[platform.machine()]
            filename = f"go{version}.linux-{arch}.tar.gz"
            with urllib.request.urlopen("https://go.dev/dl/?mode=json&include=all", timeout=60) as response:
                releases = json.load(response)
            metadata = next((item for release in releases for item in release["files"]
                             if item["filename"] == filename), None)
            if metadata is None:
                raise RuntimeError(f"Go archive not listed in official metadata: {filename}")
            with tempfile.TemporaryDirectory(prefix="install-", dir=root) as temporary:
                temporary = pathlib.Path(temporary)
                archive = temporary / "go.tar.gz"
                urllib.request.urlretrieve("https://dl.google.com/go/" + filename, archive)
                with archive.open("rb") as stream:
                    actual = file_sha256(stream)
                if actual != metadata["sha256"]:
                    raise RuntimeError(f"Go archive checksum mismatch: {actual}")
                with tarfile.open(archive) as source:
                    extract_archive(source, temporary)
                current = root / "go"
                if current.exists():
                    current.rename(root / ("go-incomplete-" + str(os.getpid())))
                (temporary / "go").rename(current)
    os.environ["PATH"] = str(exe.parent) + os.pathsep + os.environ["PATH"]
    os.environ.setdefault("GOMAXPROCS", "2")
    os.environ.setdefault("GOFLAGS", "-p=2")
    return str(exe)


if __name__ == "__main__":
    print({"node": platform.node(), "cwd": os.getcwd(), "tools": {
        n: shutil.which(n) for n in ("git", "msc", "go", "node", "codex", "gcc", "ssh")}}, flush=True)
    go = ensure_go()
    subprocess.run([go, "version"], check=True)
    subprocess.run([go, "test", "./..."], cwd="protocol", check=True)
