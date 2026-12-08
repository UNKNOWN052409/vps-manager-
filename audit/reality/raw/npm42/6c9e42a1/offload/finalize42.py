import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess

os.sched_setaffinity(0, sorted(os.sched_getaffinity(0))[:2])
stage = Path(__file__).resolve().parent
control = stage/'source-control'
evidence = stage/'evidence'
bundle = evidence/'red-green.bundle'
initial = evidence/'red-green-initial-default-packing.bundle'
if not initial.exists(): shutil.copyfile(bundle, initial)
result = subprocess.run(['git','-c','pack.threads=2','bundle','create',str(bundle),'--all'],cwd=control,capture_output=True,text=True)
verify = subprocess.run(['git','bundle','verify',str(bundle)],cwd=control,capture_output=True,text=True)
record = {'cpu_affinity': sorted(os.sched_getaffinity(0)), 'pack_threads':2,
          'initial_metadata_packer_deviation':'Initial bundle output advertised up to 12 threads; test workers were pinned to two CPUs throughout. Initial bundle retained. Subsequent driver and finalizer pin metadata processing to two CPUs.',
          'initial_bundle_sha256':hashlib.sha256(initial.read_bytes()).hexdigest(),
          'bounded_bundle_sha256':hashlib.sha256(bundle.read_bytes()).hexdigest(),
          'bundle_exit':result.returncode,'bundle_stdout':result.stdout,'bundle_stderr':result.stderr,
          'verify_exit':verify.returncode,'verify_stdout':verify.stdout,'verify_stderr':verify.stderr}
(evidence/'bounded-bundle.json').write_text(json.dumps(record,indent=2)+'\n')
print(json.dumps(record),flush=True)
raise SystemExit(result.returncode or verify.returncode)
