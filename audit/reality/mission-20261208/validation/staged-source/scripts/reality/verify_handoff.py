#!/usr/bin/env python3
"""Verify an explicit handoff index; indexed file contents are opaque bytes.

Usage: python verify_handoff.py --index HANDOFF-index.json --root REPOSITORY
Schema (no other keys):
  {"schema_version": 1, "files": [
    {"path": "relative/file.json", "size": 123, "sha256": "<64 lowercase hex>"}
  ], "acceptance": {"status": "PASS", "total": 21, "passed": 21, "failed": 0}}
The files list must be nonempty. Paths use canonical relative POSIX spelling.
Acceptance is optional: positive total = passed + failed, all integer counts;
PASS requires failed == 0, FAIL requires failed > 0. A consistent FAIL tally
can pass integrity validation; this tool does not certify acceptance or runtime.
Exit 0 means valid index and matching bytes, 1 invalid, 2 CLI usage error.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re


def _fields(value, required, optional=()):
    if not isinstance(value, dict):
        raise ValueError("expected an object")
    if not set(required) <= value.keys() or value.keys() - set(required) - set(optional):
        raise ValueError("missing or unknown schema fields")


def _object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("duplicate JSON member: " + key)
        result[key] = value
    return result


def _constant(value):
    raise ValueError("nonstandard JSON constant: " + value)


def _integer(value):
    if value == "-0":
        raise ValueError("noncanonical integer: -0")
    return int(value)


def _relative_path(value):
    if not isinstance(value, str) or not value or "\\" in value or ":" in value:
        raise ValueError("path must be a canonical relative POSIX path")
    parts = value.split("/")
    if any(part in ("", ".", "..") or part.endswith((".", " ")) for part in parts):
        raise ValueError("absolute, parent or noncanonical path")
    if any(ord(char) < 32 or ord(char) == 127 for char in value):
        raise ValueError("control character in path")
    return value


def _read_index(index_path):
    index = json.loads(Path(index_path).read_text(encoding="utf-8"),
                       object_pairs_hook=_object, parse_constant=_constant,
                       parse_int=_integer)
    _fields(index, ("schema_version", "files"), ("acceptance",))
    if type(index["schema_version"]) is not int or index["schema_version"] != 1:
        raise ValueError("schema_version must be integer 1")
    files = index["files"]
    if not isinstance(files, list) or not files:
        raise ValueError("files must be a nonempty list")
    seen = set()
    for entry in files:
        _fields(entry, ("path", "size", "sha256"))
        path = _relative_path(entry["path"])
        identity = os.path.normcase(path)
        if identity in seen:
            raise ValueError("duplicate indexed path: " + path)
        seen.add(identity)
        if type(entry["size"]) is not int or entry["size"] < 0:
            raise ValueError("size must be a nonnegative integer: " + path)
        if not isinstance(entry["sha256"], str) or not re.fullmatch(r"[0-9a-f]{64}", entry["sha256"]):
            raise ValueError("sha256 must be 64 lowercase hex characters: " + path)
    if "acceptance" in index:
        tally = index["acceptance"]
        _fields(tally, ("status", "total", "passed", "failed"))
        if any(type(tally[key]) is not int or tally[key] < 0 for key in ("total", "passed", "failed")):
            raise ValueError("acceptance counts must be nonnegative integers")
        if tally["total"] == 0 or tally["total"] != tally["passed"] + tally["failed"]:
            raise ValueError("acceptance total must be positive and equal passed + failed")
        expected = "PASS" if tally["failed"] == 0 else "FAIL"
        if tally["status"] != expected:
            raise ValueError("acceptance status contradicts terminal counts")
    return files


def verify_handoff(index_path, root):
    """Return {valid, files_checked, errors}; read only explicitly indexed files."""
    result = {"valid": False, "files_checked": 0, "errors": []}
    try:
        files = _read_index(index_path)
        base = Path(root).resolve(strict=True)
        if not base.is_dir():
            raise ValueError("root must be a directory")
    except (OSError, ValueError, RuntimeError) as error:
        result["errors"].append(str(error))
        return result
    seen = set()
    for entry in files:
        try:
            target = (base / entry["path"]).resolve(strict=True)
            try:
                target.relative_to(base)
            except ValueError:
                raise ValueError("symlink escape outside root") from None
            identity = os.path.normcase(str(target))
            if identity in seen:
                raise ValueError("duplicate resolved path")
            seen.add(identity)
            if not target.is_file():
                raise ValueError("indexed path is not a regular file")
            digest = hashlib.sha256()
            size = 0
            with target.open("rb") as stream:
                for chunk in iter(lambda: stream.read(1024 * 1024), b""):
                    size += len(chunk)
                    digest.update(chunk)
            result["files_checked"] += 1
            if size != entry["size"]:
                result["errors"].append(entry["path"] + ": size mismatch")
            if digest.hexdigest() != entry["sha256"]:
                result["errors"].append(entry["path"] + ": sha256 mismatch")
        except (OSError, ValueError, RuntimeError) as error:
            result["errors"].append(entry["path"] + ": " + str(error))
    result["valid"] = not result["errors"]
    return result


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--index", required=True, help="explicit schema_version 1 JSON index")
    parser.add_argument("--root", required=True, help="root for indexed relative paths")
    args = parser.parse_args(argv)
    result = verify_handoff(args.index, args.root)
    print(json.dumps(result, sort_keys=True))
    return 0 if result["valid"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
