"""Prepare an old-handler overlay for main's expected-failure cluster test.

This generates an audit artifact only. It neither edits sources nor runs tests.
"""

import hashlib
import json
from pathlib import Path

here = Path(__file__).resolve().parent
repo = here.parents[4]
preimage = here / "preimages/nexus/cmd/server/handlers_data.go"
expected = "7a8c45f8e876637549e0e24ff2f8d1e8d5fef1df69a18a6eb0e111bdae2af69d"
if hashlib.sha256(preimage.read_bytes()).hexdigest() != expected:
    raise SystemExit("reservoir preimage hash mismatch; baseline is inconclusive")
overlay = here / "baseline-overlay.generated.json"
overlay.write_text(
    json.dumps({"Replace": {str(repo / "nexus/cmd/server/handlers_data.go"): str(preimage)}}, indent=2) + "\n",
    encoding="utf-8",
)
print(overlay)
