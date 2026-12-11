"""Generate a Go overlay for the captured dirty baseline; never replace sources."""

import hashlib
import json
from pathlib import Path


artifact_dir = Path(__file__).resolve().parent
repository = artifact_dir.parents[3]
manifest = json.loads((artifact_dir / "preimages.json").read_text(encoding="utf-8-sig"))
captured = {entry["path"]: entry for entry in manifest["files"]}
replacements = {}
for relative in (
    "nexus/internal/dashboard/handler.go",
    "nexus/internal/dashboard/metrics.go",
):
    entry = captured[relative]
    preimage = artifact_dir / entry["preimage"]
    if hashlib.sha256(preimage.read_bytes()).hexdigest() != entry["sha256"]:
        raise SystemExit(f"preimage hash mismatch: {relative}")
    replacements[str(repository / relative)] = str(preimage)

# The added helper depends on the repaired JSON types; its baseline content is
# an empty package. New tests decode wire JSON and need no repaired type fields.
replacements[str(repository / "nexus/internal/dashboard/telemetry.go")] = str(
    artifact_dir / "baseline-package.txt"
)
print(json.dumps({"Replace": replacements}, indent=2))
