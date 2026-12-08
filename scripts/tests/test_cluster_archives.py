import hashlib
import importlib.util
import io
from pathlib import Path
import tarfile
import tempfile
import unittest

SPEC = importlib.util.spec_from_file_location(
    "cluster_bootstrap", Path(__file__).parents[1] / "audit/cluster_bootstrap.py")
bootstrap = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(bootstrap)


class ClusterArchives(unittest.TestCase):
    def test_streaming_checksum_includes_bytes_after_chunk_boundary(self):
        data = b"a" * (1024 * 1024) + b"final chunk"
        self.assertEqual(bootstrap.file_sha256(io.BytesIO(data)), hashlib.sha256(data).hexdigest())

    def archive(self, name, kind=tarfile.REGTYPE):
        data = io.BytesIO()
        with tarfile.open(fileobj=data, mode="w") as archive:
            member = tarfile.TarInfo(name)
            member.type = kind
            member.mode = 0o755
            member.size = 4 if kind == tarfile.REGTYPE else 0
            archive.addfile(member, io.BytesIO(b"tool") if member.size else None)
        data.seek(0)
        return tarfile.open(fileobj=data)

    def test_regular_tool_is_extracted_with_executable_permission(self):
        with tempfile.TemporaryDirectory() as temporary, self.archive("go/bin/go") as archive:
            bootstrap.extract_archive(archive, temporary)
            tool = Path(temporary) / "go/bin/go"
            self.assertEqual(tool.read_bytes(), b"tool")
            self.assertTrue(tool.stat().st_mode & 0o111)

    def test_traversal_and_special_files_are_rejected_before_extracting(self):
        for name, kind in [("../escape", tarfile.REGTYPE), ("/absolute", tarfile.REGTYPE),
                           ("link", tarfile.SYMTYPE), ("device", tarfile.CHRTYPE)]:
            with self.subTest(name=name), tempfile.TemporaryDirectory() as temporary:
                with self.archive(name, kind) as archive, self.assertRaises(ValueError):
                    bootstrap.extract_archive(archive, temporary)
                self.assertEqual(list(Path(temporary).iterdir()), [])
