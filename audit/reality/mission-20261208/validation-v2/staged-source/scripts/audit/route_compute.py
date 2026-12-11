"""Run on a compute worker when the head cannot fetch the pinned toolchain."""
import os
import shutil
import subprocess
import sys
route = shutil.which("ms-offload")
command = [sys.executable, *sys.argv[1:]]
if route:
    import shlex
    command = [route, shlex.join(command)]
raise SystemExit(subprocess.run(command, check=False).returncode)
