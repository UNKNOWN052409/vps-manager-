"""Read-only status of existing release04 jobs, collectors and retained files."""
import concurrent.futures,hashlib,importlib.util,json,os,pathlib,platform,sys,time
C=pathlib.Path(__file__).resolve().parent
R=pathlib.Path('/root/projects/release04')
assert pathlib.Path('/root/mscompute/gradio-terminal/studios.json').is_file(), 'head registry marker absent; no failover'
assert hashlib.sha256((R/'release04_head.py').read_bytes()).hexdigest()=='1e04072a5744def0c32ffff3c2a07bff3ba8d3fa547df24e9e3ade5e65f8aaaf'
spec=importlib.util.spec_from_file_location('release04_head',R/'release04_head.py');h=importlib.util.module_from_spec(spec);spec.loader.exec_module(h)
plan=json.loads((R/'plan.json').read_text());ph=h.digest(R/'plan.json');assert ph=='8293bc05d7fdcb3d5fa187682baccf95fdc6912780501da85fe7abf2a6f6cdc2'
peers,rh=h.registry(); stamp=str(time.time_ns()); O=C/('status-'+stamp);O.mkdir()
out={'schema':1,'observed_unix':time.time(),'head_hostname':platform.node(),'registry_sha256':rh,'plan_sha256':ph,'helper_sha256':h.digest(pathlib.Path(__file__)),'head_processes':[],'head_files':[],'documents':{},'workers':[]}
for p in pathlib.Path('/proc').iterdir():
 if not p.name.isdecimal() or int(p.name)==os.getpid(): continue
 try:
  args=(p/'cmdline').read_bytes().decode(errors='replace').split('\0')
  if not any(('release04' in a or 'retrieve_existing.py' in a or 'retrieve_existing_v4.py' in a or 'run_retrieval_v4.py' in a) and 'status_final.py' not in a for a in args):continue
  out['head_processes'].append({'pid':int(p.name),'argv':args,'cwd':os.readlink(p/'cwd'),'stat':(p/'stat').read_text(),'io':(p/'io').read_text()})
 except OSError:pass
for folder in ('dist','retained','retrieval03-parts','retrieval03-quarantined','retrieval04-parts','retrieval04-quarantined'):
 d=R/folder
 if not d.is_dir():continue
 for f in sorted(d.iterdir()):
  if f.is_file() and not f.is_symlink():out['head_files'].append({'folder':folder,'name':f.name,'bytes':f.stat().st_size,'mtime_ns':f.stat().st_mtime_ns,'sha256':h.digest(f)})
for name in ('final-controller-v4-receipt.json','retrieval04-initial.json','retrieval04-progress.json','retrieval04-error.json','final-controller-v3-receipt.json','final-controller-v2-receipt.json','final-controller-receipt.json','collection-final.json','strict-checksums-final.json','retrieval03-initial.json','retrieval03-progress.json','retrieval03-error.json','final-collector-v3.log','final-collector-v2.log','final-collector.log'):
 p=R/name
 if p.is_file() and not p.is_symlink() and p.stat().st_size<=2000000:
  raw=p.read_bytes();(O/name).write_bytes(raw);out['documents'][name]={'bytes':len(raw),'sha256':hashlib.sha256(raw).hexdigest(),'data':json.loads(raw) if name.endswith('.json') else raw.decode(errors='replace')}
code="""import hashlib,json,os,pathlib,platform,sys,time
prefix='omegavps-release04-'+sys.argv[1]+'-';roots=[d for d in pathlib.Path('/tmp').glob(prefix+'*') if d.is_dir() and not d.is_symlink()];out={'hostname':platform.node(),'observed_unix':time.time(),'jobs':[],'processes':[]}
for d in roots:
 job={'root':str(d),'receipts':[],'binaries':[]}
 for n in ('result.json','recovered-result.json'):
  f=d/n
  if f.is_file() and not f.is_symlink() and f.stat().st_size<2000000:
   b=f.read_bytes();r=json.loads(b);job['receipts'].append({'name':n,'sha256':hashlib.sha256(b).hexdigest(),'status':r.get('status'),'artifact':r.get('artifact'),'original_build_exit_code':r.get('original_build_exit_code'),'error':r.get('error')})
 for f in (d/'source/dist').glob('*'):
  if f.is_file() and not f.is_symlink():job['binaries'].append({'name':f.name,'bytes':f.stat().st_size,'mtime_ns':f.stat().st_mtime_ns})
 out['jobs'].append(job)
for p in pathlib.Path('/proc').iterdir():
 if not p.name.isdecimal() or int(p.name)==os.getpid():continue
 try:
  args=(p/'cmdline').read_bytes().decode(errors='replace').split(chr(0));cwd=os.readlink(p/'cwd')
  if any(cwd.startswith(str(d)) for d in roots) or any('release04_worker' in a or 'release04_recover_worker' in a for a in args):out['processes'].append({'pid':int(p.name),'argv':args,'cwd':cwd,'stat':(p/'stat').read_text()})
 except OSError:pass
print(json.dumps(out))
"""
needed={r['peer_name'] for r in json.loads((C/'transfer-plan.json').read_text())['rows']}|{'node-11'}
def read(t):
 try:
  data=h.remote(t,code,[ph[:16]],timeout=50)
  assert data['hostname'] in plan['prior_runtime_names'][t['name']], 'registered runtime identity mismatch'
  return {'peer':t,'observation':data}
 except Exception as e:return {'peer':t,'error_type':type(e).__name__,'error':str(e)}
with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:out['workers']=list(pool.map(read,[t for t in peers if t['name'] in needed]))
out['completed_unix']=time.time();h.save(O/'snapshot.json',out)
summary={'snapshot':str(O/'snapshot.json'),'head_hostname':out['head_hostname'],'head_processes':out['head_processes'],'head_files':out['head_files'],'documents':{n:{'sha256':d['sha256'],'status':d['data'].get('status'),'exit_code':d['data'].get('exit_code'),'retained_count':d['data'].get('retained_count'),'completed':d['data'].get('completed'),'errors':d['data'].get('errors')} for n,d in out['documents'].items() if isinstance(d['data'],dict)},'worker_statuses':[{'peer':r['peer']['name'],'error':r.get('error'),'processes':r.get('observation',{}).get('processes'),'jobs':r.get('observation',{}).get('jobs')} for r in out['workers']]}
print(json.dumps(summary),flush=True)
