"""Finish independent validation phases without hiding a failing phase."""
import subprocess
import sys
from pathlib import Path
from cluster_bootstrap import ensure_go
root = Path(__file__).resolve().parents[2]
go = ensure_go()
results = []
syntax = subprocess.run([sys.executable, '-m', 'unittest', 'discover', '-s', 'scripts/tests', '-v'], cwd=root)
if syntax.returncode:
    raise SystemExit(syntax.returncode)
p = subprocess.run([go, 'test', '-race', '-count=20', '-timeout=60s', '-run', '^TestSendLoop(SendsResult|SendsStateEvent|SendsStreamFrame|KeepaliveCancel)$', './cmd/agent'], cwd=root / 'sentry', text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120)
import json
print('AUDIT_SENDLOOP_STRESS_JSON ' + json.dumps(dict(exit_code=p.returncode, output=p.stdout)), flush=True)
results.append(p.returncode)
for args in [('races',), ('tools', '--only', 'lint', '--only', 'go_format')]:
    results.append(subprocess.run([sys.executable, 'scripts/audit/final_verify.py', *args], cwd=root).returncode)
raise SystemExit(int(any(results)))
