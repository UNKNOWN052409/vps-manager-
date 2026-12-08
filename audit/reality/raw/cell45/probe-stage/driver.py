import hashlib,json,os,pathlib,shutil,signal,subprocess,time
root=pathlib.Path(__file__).resolve().parent
allowed=sorted(os.sched_getaffinity(0));os.sched_setaffinity(0,set(allowed[:2]))
os.environ.update(UV_THREADPOOL_SIZE='2',OMP_NUM_THREADS='2',OPENBLAS_NUM_THREADS='2',MKL_NUM_THREADS='2')
started=time.monotonic()
cmd=['/usr/bin/node','--v8-pool-size=1',str(root/'probe.cjs')]
env={k:v for k,v in os.environ.items() if not k.startswith(('FABRIC_','NEXUS_','NODE_','SENTRY_','OMEGAVPS_'))}
p=subprocess.Popen(cmd,cwd=str(root),env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True,start_new_session=True)
timed_out=False
try:stdout,stderr=p.communicate(timeout=25)
except subprocess.TimeoutExpired:
 timed_out=True;os.killpg(p.pid,signal.SIGKILL);stdout,stderr=p.communicate()
receipt={'schema':'cell45.offload-receipt.v1','node':os.uname().nodename,'command':cmd,'cpu_affinity':sorted(os.sched_getaffinity(0)),'max_jobs':1,'max_cpu_per_job':2,'exit':p.returncode,'timeout':timed_out,'seconds':round(time.monotonic()-started,3),'stdout':stdout,'stderr':stderr,'inputs':{n:hashlib.sha256((root/n).read_bytes()).hexdigest() for n in ['fabric-cell.js','probe.cjs','driver.py']}}
(root/'probe-receipt.json').write_text(json.dumps(receipt,indent=2)+'\n')
print(json.dumps(receipt),flush=True)
raise SystemExit(p.returncode if not timed_out else 124)
