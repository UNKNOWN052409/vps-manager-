import base64, gzip, hashlib, json, os, pathlib, re, shutil, socket, subprocess, sys, tempfile, time, zlib
job = int(sys.argv[1]); packed = sys.argv[2]
workspace = pathlib.Path(tempfile.mkdtemp(prefix='download35-job-'))
receipt = {'job': job, 'host': socket.gethostname(), 'startedAt': time.time()}
rc = 1
try:
    available = sorted(os.sched_getaffinity(0))
    slots = max(1, len(available) // 2)
    offset = 2 * (job % slots)
    affinity = available[offset:offset+2] or available[:2]
    os.sched_setaffinity(0, set(affinity))
    receipt['cpusAllowed'] = affinity
    data = json.loads(gzip.decompress(base64.b64decode(packed)))
    for name, content in data.items():
        target = workspace / name
        if not target.resolve().is_relative_to(workspace.resolve()): raise RuntimeError('unsafe payload path')
        target.parent.mkdir(parents=True, exist_ok=True); target.write_text(content)
    node = shutil.which('node')
    if not node: raise RuntimeError('Node runtime absent; no installation attempted')
    env = dict(os.environ, UV_THREADPOOL_SIZE='2', R35_CPU_BOUND=','.join(map(str, affinity)))
    if job < 16: args = ['robustness', str(job // 8), str(job % 8), '8']
    elif job < 18: args = ['causal', str(job - 16)]
    elif job == 18: args = ['controls']
    else: args = None
    if args is not None:
        command = [node, '--v8-pool-size=1', 'scripts/reality/test_download35.cjs'] + args
        result = subprocess.run(command, cwd=workspace, env=env, text=True, capture_output=True, timeout=45)
        receipt.update(command=command, returncode=result.returncode, stderr=result.stderr)
        marker = 'R35_RECEIPT_JSON:'
        line = next((line for line in result.stdout.splitlines() if line.startswith(marker)), None)
        if line is None: raise RuntimeError('fixture receipt absent: ' + result.stdout[-4000:])
        receipt['fixtureReceipt'] = json.loads(line[len(marker):])
        rc = result.returncode
    else:
        checks = []
        for name in ['bridge-pkg/bin/download-and-run.js','transfer/bin/download-and-run.js','scripts/reality/test_download35.cjs']:
            check = subprocess.run([node, '--check', name], cwd=workspace, env=env, text=True, capture_output=True, timeout=15)
            checks.append({'path': name, 'sha256': hashlib.sha256((workspace / name).read_bytes()).hexdigest(), 'returncode': check.returncode, 'stdout': check.stdout, 'stderr': check.stderr})
        receipt['syntax'] = checks
        rc = 0 if all(x['returncode'] == 0 for x in checks) else 1
except Exception as error:
    receipt['driverError'] = repr(error); rc = 1
finally:
    try:
        if workspace.parent != pathlib.Path(tempfile.gettempdir()) or not workspace.name.startswith('download35-job-'): raise RuntimeError('unsafe cleanup root')
        shutil.rmtree(workspace)
        receipt['scratchRemoved'] = not workspace.exists()
    except Exception as error:
        receipt['cleanupError'] = repr(error); rc = 1
receipt['exitCode'] = rc; receipt['finishedAt'] = time.time()
print('R35_ZRECEIPT:' + base64.b64encode(zlib.compress(json.dumps(receipt, sort_keys=True).encode())).decode(), flush=True)
sys.exit(rc)
