#!/usr/bin/env python3
"""R35: stage exact owned sources, run 20 bounded batch jobs, retain raw receipts."""
import base64, concurrent.futures, gzip, hashlib, json, os, pathlib, re, shlex, shutil, subprocess, sys, time, zlib
ROOT = pathlib.Path(__file__).resolve().parents[2]
RAW = ROOT / 'audit/reality/raw/download35'
RAW.mkdir(parents=True, exist_ok=True)
if '--backup' in sys.argv:
    executable = shutil.which('ms-sync')
    backup = {'requestedTool': 'ms-sync', 'executable': executable, 'localWindowsExecutableFound': False, 'scope': str(ROOT), 'recordedAt': time.time()}
    if executable:
        try:
            result = subprocess.run([executable], cwd=ROOT, text=True, capture_output=True, timeout=90)
            backup.update(status='succeeded' if result.returncode == 0 else 'failed', exitCode=result.returncode, stdout=result.stdout, stderr=result.stderr)
        except Exception as error:
            backup.update(status='failed', error=repr(error))
    else:
        backup.update(status='unavailable', reason='ms-sync executable absent on the offload head; no installation or substitute backup attempted')
    (RAW / 'backup.json').write_text(json.dumps(backup, indent=2) + '\n')
    print(json.dumps(backup, indent=2))
    raise SystemExit(0)
if len(sys.argv) > 1 and sys.argv[1] == 'probe':
    file = pathlib.Path('/root/mscompute/rust-scheduler/src/main.rs')
    text = file.read_text()
    lines = text.splitlines()
    print(json.dumps({'batchInterface': ['\n'.join(lines[max(0,i-3):i+10]) for i, line in enumerate(lines) if 'tasks-file' in line or 'fn cmd_batch' in line or 'fn run_batch' in line]}, indent=2))
    raise SystemExit(0)
paths = ['bridge-pkg/bin/download-and-run.js','transfer/bin/download-and-run.js','scripts/reality/test_download35.cjs', 'audit/reality/raw/download35/preimages/bridge-pkg__bin__download-and-run.js', 'audit/reality/raw/download35/preimages/transfer__bin__download-and-run.js']
payload = {name: (ROOT / name).read_text() for name in paths}
encoded = base64.b64encode(gzip.compress(json.dumps(payload).encode(), mtime=0)).decode()
job_script = base64.b64encode((ROOT / 'scripts/reality/download35_job.py').read_bytes()).decode()
python = 'import base64;exec(base64.b64decode(' + repr(job_script) + '))'
tasks = ['python3 -c ' + shlex.quote(python) + ' ' + str(i) + ' ' + shlex.quote(encoded) for i in range(20)]
(ROOT / 'tasks.txt').write_text('\n'.join(tasks) + '\n')
(RAW / 'tasks.txt').write_text('\n'.join(tasks) + '\n')
binding = {'createdAt': time.time(), 'jobCount': 20, 'maxCpusPerJob': 2, 'publicNetworkFixtures': False, 'sourceBinding': [{'path': name, 'sha256': hashlib.sha256((ROOT/name).read_bytes()).hexdigest()} for name in paths]}
(RAW / 'execution-binding.json').write_text(json.dumps(binding, indent=2) + '\n')
command = ['msc', 'rs', 'batch', '--tasks-file', 'tasks.txt']
if '--head-fallback' in sys.argv:
    command = ['head-existing-runtime-fallback', '--max-cpus-per-job', '2']
    workers = min(20, max(1, len(os.sched_getaffinity(0)) // 2))
    def execute(index):
        return subprocess.run([sys.executable, '-c', 'import base64;exec(base64.b64decode(' + repr(job_script) + '))', str(index), encoded], cwd=ROOT, text=True, capture_output=True, timeout=60)
    with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
        completed = list(pool.map(execute, range(20)))
    class Result: pass
    result = Result()
    result.stdout = '\n'.join(item.stdout for item in completed)
    result.stderr = '\n'.join(item.stderr for item in completed)
    result.returncode = 0 if all(item.returncode == 0 for item in completed) else 1
else:
    result = subprocess.run(command, cwd=ROOT, text=True, capture_output=True, timeout=210)
(RAW / 'batch.stdout.log').write_text(result.stdout)
(RAW / 'batch.stderr.log').write_text(result.stderr)
receipts = []
for token in re.findall(r'R35_ZRECEIPT:([A-Za-z0-9+/=]+)', result.stdout):
    receipt = json.loads(zlib.decompress(base64.b64decode(token)))
    if any(existing['job'] == receipt['job'] for existing in receipts): continue
    receipts.append(receipt)
    (RAW / ('job-%02d.json' % receipt['job'])).write_text(json.dumps(receipt, indent=2) + '\n')
summary = {'command': command, 'batchExitCode': result.returncode, 'expectedJobs': 20, 'receivedJobs': len(receipts), 'hosts': sorted({r['host'] for r in receipts}), 'failedJobs': [r['job'] for r in receipts if r['exitCode'] != 0], 'expectations': sum(r.get('fixtureReceipt',{}).get('passedExpectations',0) for r in receipts), 'unexpected': sum(r.get('fixtureReceipt',{}).get('unexpected',0) for r in receipts)}
(RAW / 'execution-summary.json').write_text(json.dumps(summary, indent=2) + '\n')
print(json.dumps(summary, indent=2))
for r in receipts:
    bad = [x for x in r.get('fixtureReceipt',{}).get('results',[]) if x['pass'] != x['expectedPass']]
    if bad: print(json.dumps({'job':r['job'],'unexpected':bad}, indent=2))
if len(receipts) != 20: print('batch stdout tail: ' + result.stdout[-6000:]); print('batch stderr: ' + result.stderr[-2000:])
sys.exit(0 if result.returncode == 0 and len(receipts) == 20 and not summary['failedJobs'] else 1)
