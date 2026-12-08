"""Retrieve existing release04 binaries only. No compilation or binary execution."""
import concurrent.futures,hashlib,importlib.util,json,os,pathlib,platform,shlex,shutil,subprocess,sys,time
C=pathlib.Path(__file__).resolve().parent
R=pathlib.Path('/root/projects/release04')
if not pathlib.Path('/root/mscompute/gradio-terminal/studios.json').is_file(): raise RuntimeError('head registry marker absent; refusing failover')
assert hashlib.sha256((R/'release04_head.py').read_bytes()).hexdigest()=='1e04072a5744def0c32ffff3c2a07bff3ba8d3fa547df24e9e3ade5e65f8aaaf'
spec=importlib.util.spec_from_file_location('release04_head',R/'release04_head.py');h=importlib.util.module_from_spec(spec);spec.loader.exec_module(h)
start=time.time(); helper=h.digest(pathlib.Path(__file__)); tp_raw=(C/'transfer-plan.json').read_bytes();tp=json.loads(tp_raw)
assert h.digest(R/'plan.json')==tp['source_plan_sha256']
plan=json.loads((R/'plan.json').read_text()); peers,rh=h.registry()
assert len(tp['rows'])==9 and [x['target'] for x in tp['rows']]==plan['matrix']
# Fail before writing if any earlier owned collector remains active.
active=[]
for p in pathlib.Path('/proc').iterdir():
 if not p.name.isdecimal() or int(p.name)==os.getpid(): continue
 try: args=(p/'cmdline').read_bytes().decode().split('\0')
 except (OSError,UnicodeError): continue
 if any(a in ('/root/projects/release04/release04_collect_final.py','/root/projects/release04/release04_collect_final_v2.py','/root/projects/release04/release04_collect_recovered.py','release04_collect_final.py','release04_collect_final_v2.py','release04_collect_recovered.py','/root/projects/release04-transfer-control/retrieve_existing.py','/root/projects/release04-transfer-control/retrieve_existing_v4.py') for a in args): active.append({'pid':int(p.name),'argv':args})
if active: raise RuntimeError('earlier owned collector still active: '+json.dumps(active))
control_snapshot=R/'retrieval04-control';control_snapshot.mkdir(exist_ok=True)
for n in ('retrieve_existing.py','transfer-plan.json'):shutil.copyfile(C/n,control_snapshot/n)
h.save(R/'retrieval04-initial.json',{'observed_unix':time.time(),'head_hostname':platform.node(),'no_earlier_collectors':True,'existing_retained':[{'name':p.name,'bytes':p.stat().st_size,'sha256':h.digest(p)} for p in (R/'retained').iterdir() if p.is_file() and not p.is_symlink()]})
parts=R/'retrieval04-parts';parts.mkdir(exist_ok=True);retained=R/'retained';retained.mkdir(exist_ok=True);q=R/'retrieval04-quarantined';q.mkdir(exist_ok=True)
remote_code="""import hashlib,json,os,pathlib,platform,sys
p=pathlib.Path(sys.argv[1]); expected=sys.argv[2]; size=int(sys.argv[3]); offset=int(sys.argv[4]); host=sys.argv[5]; head_host=sys.argv[6]
assert platform.node()==host and host!=head_host
try: head_marker=pathlib.Path('/root/mscompute/gradio-terminal/studios.json').is_file()
except PermissionError:
 assert os.geteuid()!=0
 head_marker='PERMISSION_DENIED_NON_ROOT'
assert head_marker is not True
assert not p.is_symlink() and p.is_file() and p.stat().st_size==size
h=hashlib.sha256()
with p.open('rb') as f:
 for b in iter(lambda:f.read(1048576),b''): h.update(b)
assert h.hexdigest()==expected and 0<=offset<=size
print(json.dumps({'release04_source':True,'hostname':platform.node(),'path':str(p),'sha256':expected,'bytes':size,'offset':offset,'head_marker_probe':head_marker}),file=sys.stderr,flush=True)
with p.open('rb') as f:
 f.seek(offset)
 while True:
  b=f.read(65536)
  if not b:break
  sys.stdout.buffer.write(b)
sys.stdout.buffer.flush()
"""
def valid(p,a,m):
 return not p.is_symlink() and p.is_file() and p.stat().st_size==a['bytes'] and h.digest(p)==a['sha256'] and h.target_header(p,m['goos'],m['goarch'])
def transfer(row):
 r=row['receipt'];m=row['target'];a=r['artifact_result'];name=m['artifact'];dst=retained/name;part=parts/(name+'.part');events=[]
 assert r['status']=='ARTIFACT_VALIDATED_COMPILE_EXIT_UNKNOWN' and r['original_build_exit_code'] is None
 assert h.digest(R/row['receipt_local_relative'])==row['receipt_sha256']
 assert name==r['artifact'] and '/' not in name and a['path']==r['root']+'/source/dist/'+name
 target=next(t for t in peers if t['name']==row['peer_name'])
 assert r['hostname'] in plan['prior_runtime_names'][target['name']] and r['hostname']!=platform.node()
 if valid(dst,a,m):return dict(row,head_path=str(dst),transfer_events=[{'action':'reused_existing_full_hash_verified_retained'}],local_bytes_verified=True)
 prev=R/'dist'/name
 if valid(prev,a,m):shutil.copyfile(prev,part);events.append({'action':'copied_existing_full_hash_verified_dist','path':str(prev)})
 for attempt in range(1,4):
  if valid(part,a,m):break
  if part.is_symlink():raise RuntimeError('part symlink')
  offset=part.stat().st_size if part.exists() else 0
  if offset>a['bytes']:raise RuntimeError('part larger than expected')
  current,current_sha=h.registry()
  if target not in current:raise RuntimeError('registry changed target')
  args=['ssh','-C','-T','-p','2222',*h.SSH,'ms-terminal@'+target['host'],shlex.join(['python3','-c',remote_code,a['path'],a['sha256'],str(a['bytes']),str(offset),r['hostname'],platform.node()])]
  event={'attempt':attempt,'argv':args,'head_hostname':platform.node(),'registry_sha256':current_sha,'peer':target,'offset':offset,'started_unix':time.time()}
  with part.open('ab') as f:
   p=subprocess.Popen(args,stdout=f,stderr=subprocess.PIPE)
   try:err=p.communicate(timeout=240)[1];event['exit_code']=p.returncode
   except subprocess.TimeoutExpired:p.kill();err=p.communicate()[1];event.update(exit_code=p.returncode,timeout_seconds=240)
  event.update(finished_unix=time.time(),bytes_after=part.stat().st_size,stderr=err.decode(errors='replace'),stderr_sha256=hashlib.sha256(err).hexdigest())
  events.append(event);h.save(parts/(name+'.transport.json'),events)
  print(json.dumps({'artifact':name,'transfer_attempt':attempt,'bytes':event['bytes_after'],'expected':a['bytes'],'transport_exit':event['exit_code'],'timeout':event.get('timeout_seconds')}),flush=True)
  if p.returncode==0 and not valid(part,a,m):raise RuntimeError('completed transfer hash/header mismatch '+name)
 if not valid(part,a,m):raise RuntimeError('transfer remains incomplete '+name)
 if dst.exists():
  if dst.is_symlink() or dst.resolve().parent!=retained.resolve():raise RuntimeError('unsafe retained replacement')
  dest=q/(name+'.'+str(time.time_ns())+'.partial');event={'action':'preserved_prior_incomplete_retained','from':str(dst),'to':str(dest),'bytes':dst.stat().st_size,'sha256':h.digest(dst)};dst.rename(dest);events.append(event)
 if part.resolve().parent!=parts.resolve() or dst.parent.resolve()!=retained.resolve():raise RuntimeError('owned path escape')
 os.replace(part,dst)
 assert valid(dst,a,m)
 return dict(row,peer=target,head_path=str(dst),head_sha256=h.digest(dst),transfer_events=events,local_bytes_verified=True)
results=[];errors=[];exitcode=2
try:
 with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
  futures={pool.submit(transfer,row):row for row in tp['rows']}
  for future in concurrent.futures.as_completed(futures):
   row=futures[future]
   try:results.append(future.result())
   except Exception as e:errors.append({'artifact':row['target']['artifact'],'error_type':type(e).__name__,'error':str(e)})
   h.save(R/'retrieval04-progress.json',{'head_hostname':platform.node(),'completed':len(results),'errors':errors,'observed_unix':time.time()})
   print(json.dumps({'retained_complete':len(results),'errors':errors}),flush=True)
 if errors or len(results)!=9:raise RuntimeError('not all nine existing artifacts retained')
 results.sort(key=lambda row:row['target']['id']);checks=[];lines=[]
 for row in results:
  a=row['receipt']['artifact_result'];name=row['target']['artifact'];line=a['sha256']+'  '+name+'\n';lines.append(line);(retained/(name+'.sha256')).write_text(line)
  argv=['sha256sum','--check','--strict',name+'.sha256'];p=subprocess.run(argv,cwd=retained,capture_output=True,text=True);checks.append({'argv':argv,'exit_code':p.returncode,'stdout':p.stdout,'stderr':p.stderr})
 (retained/'SHA256SUMS.txt').write_text(''.join(lines));(retained/'sha256sums.txt').write_bytes((retained/'SHA256SUMS.txt').read_bytes())
 for argv in (['sha256sum','--check','--strict','SHA256SUMS.txt'],['sha256sum','--check','--strict','sha256sums.txt'],['cmp','SHA256SUMS.txt','sha256sums.txt']):
  p=subprocess.run(argv,cwd=retained,capture_output=True,text=True);checks.append({'argv':argv,'exit_code':p.returncode,'stdout':p.stdout,'stderr':p.stderr})
 h.save(R/'strict-checksums-final.json',{'controller_helper_sha256':helper,'head_hostname':platform.node(),'checks':checks,'manifest_sha256':h.digest(retained/'SHA256SUMS.txt'),'all_passed':len(checks)==12 and all(x['exit_code']==0 for x in checks)})
 if len(checks)!=12 or any(x['exit_code'] for x in checks):raise RuntimeError('strict12 failed')
 result={'schema':1,'status':'ARTIFACTS_VALIDATED_COMPILE_EXIT_UNKNOWN','head_hostname':platform.node(),'head_registry_sha256':rh,'helper_sha256':helper,'transfer_plan_sha256':hashlib.sha256(tp_raw).hexdigest(),'source_plan_sha256':tp['source_plan_sha256'],'retained_count':9,'expected_count':9,'original_compile_exit_unknown_count':9,'full_successful_build_receipts':False,'unmodified_script_executed':False,'source05_only_current07_not_certified':True,'strict_check_count':12,'all_strict_checks_passed':True,'strict_checksums_sha256':h.digest(R/'strict-checksums-final.json'),'artifacts':results,'errors':errors,'completed_unix':time.time()}
 h.save(R/'collection-final.json',result);exitcode=0
except Exception as e:
 h.save(R/'retrieval04-error.json',{'error_type':type(e).__name__,'error':str(e),'errors':errors,'completed':len(results),'observed_unix':time.time()});print(json.dumps({'status':'BLOCKED','error':str(e),'retained_count':len(results)}),flush=True)
finally:
 h.save(R/'final-controller-v4-receipt.json',{'argv':sys.argv,'helper_sha256':helper,'transfer_plan_sha256':hashlib.sha256(tp_raw).hexdigest(),'started_unix':start,'finished_unix':time.time(),'head_hostname':platform.node(),'exit_code':exitcode,'retained_count':len(results),'scope':'existing artifact retrieval and strict checksums only; original compile exits UNKNOWN; no build rerun'})
print(json.dumps({'controller_exit':exitcode,'retained_count':len(results),'head_hostname':platform.node()}),flush=True)
raise SystemExit(exitcode)
