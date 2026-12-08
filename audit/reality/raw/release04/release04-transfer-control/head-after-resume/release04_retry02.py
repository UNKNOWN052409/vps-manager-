import base64,hashlib,json,pathlib,platform,shlex,subprocess,time
import release04_head as h
root=h.ROOT; plan=json.loads((root/'plan.json').read_text()); ph=h.digest(root/'plan.json'); targets,rh=h.registry(); wh=h.digest(root/'release04_worker-retry02.py'); attempt='retry02-'+str(time.time_ns()); rd=root/'rounds'/attempt; rd.mkdir(parents=True)
# Only the Windows server cache miss is retried. Already passing binaries are untouched.
bundle_bytes=__import__('zlib').compress(json.dumps({k:base64.b64encode((root/f).read_bytes()).decode() for k,f in [('plan','plan.json'),('source','source05.json'),('oracle','format-oracle05.json')]},separators=(',',':')).encode())
folder='/tmp/omegavps-release04-retry02-input-'+ph[:16]; capsule=json.dumps({'files':{'release04_worker-retry02.py':base64.b64encode((root/'release04_worker-retry02.py').read_bytes()).decode(),'bundle.json.z':base64.b64encode(bundle_bytes).decode()},'head':platform.node(),'runtimes':sorted({v for xs in plan['prior_runtime_names'].values() for v in xs})}).encode(); ch=h.sha(capsule)
installer="import base64,hashlib,json,pathlib,platform,sys; b=sys.stdin.buffer.read(2000000); assert hashlib.sha256(b).hexdigest()==sys.argv[1]; v=json.loads(b); assert platform.node()!=v['head'] and platform.node() in v['runtimes']; d=pathlib.Path(sys.argv[2]); d.mkdir(mode=0o700,exist_ok=True)\nfor n,s in v['files'].items():\n p=d/n; data=base64.b64decode(s); assert not p.is_symlink() and (not p.exists() or p.read_bytes()==data)\n if not p.exists(): p.write_bytes(data)\nprint(json.dumps({'hostname':platform.node(),'capsule_sha256':sys.argv[1]}))"
def install(t):
 try:
  p=subprocess.run(['ssh','-T','-p','2222',*h.SSH,'ms-terminal@'+t['host'],shlex.join(['python3','-c',installer,ch,folder])],input=capsule,capture_output=True,timeout=60); r={'peer':t,'exit_code':p.returncode}
  if p.returncode: r['error']=p.stderr.decode(errors='replace')[-300:]
  else:
   r['receipt']=json.loads(p.stdout); assert r['receipt']['hostname'] in plan['prior_runtime_names'][t['name']]
  return r
 except Exception as e: return {'peer':t,'error':str(e)}
with __import__('concurrent.futures',fromlist=['ThreadPoolExecutor']).ThreadPoolExecutor(max_workers=6) as pool: staged=list(pool.map(install,targets))
h.save(rd/'input-staging.json',{'results':staged,'capsule_sha256':ch})
assert all(x.get('exit_code')==0 and 'error' not in x for x in staged)
commands=[shlex.join(['python3','-c',"import json,platform; print(json.dumps({'role':'HEAD_EXCLUSION_CONTROL','hostname':platform.node(),'build_executed':False}))"]),shlex.join(['python3',folder+'/release04_worker-retry02.py','@'+folder+'/bundle.json.z','nexus-server-windows-amd64.exe',platform.node(),wh])]
tasks=rd/'tasks.txt';tasks.write_text('\n'.join(commands)+'\n');argv=['msc','rs','batch','--project','release04','--tasks-file',str(tasks),'--per-node','1','--retries','0','--min-mem-mb','3072','--json']; h.save(rd/'dispatch-context.json',{'head_hostname':platform.node(),'head_registry_sha256':rh,'plan_sha256':ph,'worker_helper_sha256':wh,'task_count':2,'build_count':1,'artifact':'nexus-server-windows-amd64.exe','reason':'retry only offline missing go-strftime v0.1.9; enable standard sum-verified dependency proxy','started_unix':time.time()}); print(json.dumps({'retry_dispatch':argv,'worker_helper_sha256':wh}),flush=True)
start=time.time()
with (rd/'msc-batch.log').open('wb') as f: p=subprocess.Popen(argv,stdout=f,stderr=subprocess.STDOUT); code=p.wait()
h.save(rd/'msc-batch-receipt.json',{'argv':argv,'started_unix':start,'finished_unix':time.time(),'exit_code':code,'log_sha256':h.digest(rd/'msc-batch.log'),'log_bytes':(rd/'msc-batch.log').stat().st_size}); print(json.dumps({'retry_exit':code,'round':str(rd)}),flush=True)
