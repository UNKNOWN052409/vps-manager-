"""Validate and seal job contracts before submitting immutable source jobs."""
import argparse
import base64
import copy
import json
from pathlib import Path
import re

from packet_worker import canonical_job_sha256, receipt_binding, validate_commands


def seal_jobs(jobs, archive_sha256):
    if not isinstance(archive_sha256, str) or not re.fullmatch(r"[0-9a-f]{64}", archive_sha256):
        raise ValueError("invalid source archive digest")
    if not isinstance(jobs, list) or not jobs:
        raise ValueError("jobs must be nonempty")
    sealed = []
    ids, attempts = set(), set()
    for item in jobs:
        if not isinstance(item, dict):
            raise ValueError("job must be an object")
        job = copy.deepcopy(item)
        identifier = job.get("id")
        if not isinstance(identifier, str) or not re.fullmatch(r"[A-Za-z0-9_-]{1,128}", identifier):
            raise ValueError("unsafe job ID")
        if identifier in ids:
            raise ValueError("duplicate job ID")
        ids.add(identifier)
        binding = receipt_binding(job)  # Reject supplied-but-wrong hashes, never repair silently.
        if binding["binding_status"] != "bound":
            raise ValueError("unbound submission")
        key = (binding["cohort_id"], binding["attempt_id"])
        if key in attempts:
            raise ValueError("duplicate attempt identity")
        attempts.add(key)
        validate_commands(job.get("commands"))
        job["job_sha256"] = canonical_job_sha256(job)
        sealed.append(job)
    root = "/tmp/omegavps-reality-" + archive_sha256[:20]
    tasks = "".join("python3 " + root + "/scripts/reality/run_source_job.py " +
                    base64.b64encode(json.dumps(job, separators=(",", ":")).encode()).decode() + "\n"
                    for job in sealed)
    return sealed, tasks


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--jobs", required=True)
    parser.add_argument("--source", required=True)
    parser.add_argument("--sealed-jobs", required=True)
    parser.add_argument("--tasks", required=True)
    args = parser.parse_args()
    source = json.loads(Path(args.source).read_text())
    sealed, tasks = seal_jobs(json.loads(Path(args.jobs).read_text()), source["archive_sha256"])
    # Do not overwrite evidence from a previous attempt. Validate before writing either file.
    for filename in (args.sealed_jobs, args.tasks):
        if Path(filename).exists():
            raise FileExistsError(filename)
    with Path(args.sealed_jobs).open("x") as stream:
        stream.write(json.dumps(sealed, indent=2, allow_nan=False) + "\n")
    with Path(args.tasks).open("x") as stream:
        stream.write(tasks)
    print(json.dumps({"sealed_jobs": len(sealed), "archive_sha256": source["archive_sha256"]}))


if __name__ == "__main__":
    main()
