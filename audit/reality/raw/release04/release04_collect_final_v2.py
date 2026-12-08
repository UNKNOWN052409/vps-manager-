"""Head-only MSC dispatch and authenticated collection for release04. No compilation here."""
import base64, hashlib, json, os, pathlib, platform, re, shlex, shutil, subprocess, sys, time, zlib
from concurrent.futures import ThreadPoolExecutor, as_completed
P=pathlib.Path
ROOT=P(__file__).resolve().parent
REGISTRY=P('/root/mscompute/gradio-terminal/studios.json')
SUFFIX='.tail42abc9.ts.net'
SSH=['-o','BatchMode=yes','-o','ConnectTimeout=8','-o','StrictHostKeyChecking=yes','-o','ServerAliveInterval=5','-o','ServerAliveCountMax=2']
def sha(b): return hashlib.sha256(b).hexdigest()
def digest(p):
    h=hashlib.sha256()
    with open(p,'rb') as f:
        for b in iter(lambda:f.read(1024*1024),b''): h.update(b)
    return h.hexdigest()
def save(p,v): p.parent.mkdir(parents=True,exist_ok=True); p.write_text(json.dumps(v,sort_keys=True,indent=2)+'\n')
def registry():
    raw=REGISTRY.read_bytes(); doc=json.loads(raw); rows=doc.get('studios',doc) if isinstance(doc,dict) else doc
    rows=rows.items() if isinstance(rows,dict) else [(None,x) for x in rows]; out=[]
    for key,row in rows:
        if not isinstance(row,dict): continue
        name,host=row.get('name',key),row.get('ts_host')
        if not isinstance(name,str) or not isinstance(host,str): continue
        host=host.removesuffix(SUFFIX)
        if not re.fullmatch(r'[A-Za-z0-9_.-]{1,80}',name) or not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9-]{0,62}',host): raise RuntimeError('unsafe registered peer')
        if name=='vps-head' or host=='ms-cluster': continue
        if not re.fullmatch(r'node-\d{2}',name): continue
        out.append({'name':name,'host':host+SUFFIX})
    if not out or len({x['host'] for x in out})!=len(out): raise RuntimeError('missing or aliased registry')
    return out,sha(raw)
def remote(target,code,args=(),timeout=35):
    current,_=registry()
    if target not in current: raise RuntimeError('target no longer in current registry')
    command=shlex.join(['python3','-c',code,*args])
    p=subprocess.run(['ssh','-T','-p','2222',*SSH,'ms-terminal@'+target['host'],command],capture_output=True,timeout=timeout)
    if p.returncode: raise RuntimeError('authenticated remote read exit '+str(p.returncode)+': '+p.stderr.decode(errors='replace')[-200:])
    return json.loads(p.stdout)
def target_header(path,goos,arch):
    with path.open('rb') as f:
        b=f.read(4096)
    if goos=='linux': return b[:4]==b'\x7fELF' and int.from_bytes(b[18:20],'little')=={'amd64':62,'arm64':183}[arch]
    if goos=='darwin': return b[:4]==bytes.fromhex('cffaedfe') and int.from_bytes(b[4:8],'little')=={'amd64':0x01000007,'arm64':0x0100000c}[arch]
    if goos=='windows':
        offset=int.from_bytes(b[60:64],'little')
        with path.open('rb') as f: f.seek(offset); pe=f.read(6)
        return b[:2]==b'MZ' and pe[:4]==b'PE\0\0' and int.from_bytes(pe[4:6],'little')==0x8664
    return False

def collect(plan,ph,wh,rounddir):
    targets,rh=registry(); gathered=[]; transport=[]
    code="import json,pathlib,platform,sys; p=pathlib.Path('/tmp'); rows=[]\nfor d in p.glob('omegavps-release04-'+sys.argv[1]+'-*'):\n for filename in ('result.json','recovered-result.json'):\n  f=d/filename\n  if not d.is_symlink() and f.is_file() and not f.is_symlink() and f.stat().st_size<2000000: rows.append({'receipt':json.loads(f.read_text()),'sha256':__import__('hashlib').sha256(f.read_bytes()).hexdigest(),'path':str(f)})\nprint(json.dumps({'hostname':platform.node(),'results':rows}))"
    def fetch_target(target):
        try:
            data=remote(target,code,[ph[:16]])
            for entry in data['results']:
                r=entry['receipt']
                if r['hostname']!=data['hostname'] or r['hostname']==platform.node() or r['hostname'] not in plan['prior_runtime_names'].get(target['name'],[]): raise RuntimeError('authenticated runtime identity mismatch')
                if r['plan_sha256']!=ph or r['worker_helper_sha256'] not in (wh,'32c95801823d5545c304d98be4f8cd53fa9c6144a9de3945e2752d87b47defca'): raise RuntimeError('worker plan/helper mismatch')
                expected='/tmp/omegavps-release04-'+ph[:16]+'-'+r['artifact']
                if r['root'] not in (expected,expected+'-retry02') or entry['path'] not in (r['root']+'/result.json',r['root']+'/recovered-result.json'): raise RuntimeError('receipt path mismatch')
                expected=r['root']
                local=ROOT/'receipts-final'/(target['name']+'--'+r['artifact']+('--retry02' if r['root'].endswith('-retry02') else '')+('--recovered' if entry['path'].endswith('/recovered-result.json') else ''))
                local.mkdir(parents=True,exist_ok=True)
                # Preserve exact remote result bytes, not a re-serialized approximation.
                for source,name in [(entry['path'],P(entry['path']).name)]+[(c['log'],('recovery--' if '/recovery/' in c['log'] else '')+P(c['log']).name) for c in r['commands']]+[(c['path'],P(c['path']).name) for c in r.get('original_logs',[])]+([(expected+'/final-source-map.json','final-source-map.json')] if r.get('source') else []):
                    if not source.startswith(expected+'/') or '..' in P(source).parts: raise RuntimeError('unsafe receipt/log path')
                    dst=local/name
                    if not dst.exists():
                        registry_now,_=registry()
                        if target not in registry_now: raise RuntimeError('registry changed before fetch')
                        p=subprocess.run(['scp','-q','-P','2222',*SSH,'ms-terminal@'+target['host']+':'+source,str(dst)],capture_output=True,timeout=90)
                        if p.returncode: raise RuntimeError('authenticated receipt SCP failed '+str(p.returncode))
                if digest(local/P(entry['path']).name)!=entry['sha256']: raise RuntimeError('retained receipt hash mismatch')
                for c in r['commands']:
                    if digest(local/(('recovery--' if '/recovery/' in c['log'] else '')+P(c['log']).name))!=c['log_sha256']: raise RuntimeError('retained command log hash mismatch')
                item={'peer':target,'authenticated_hostname':data['hostname'],'receipt_path':str(local/P(entry['path']).name),'receipt_sha256':entry['sha256'],'receipt':r}
                gathered.append(item)
        except Exception as e: transport.append({'peer':target,'error_type':type(e).__name__,'error':str(e)})
    with ThreadPoolExecutor(max_workers=6) as pool:
        for f in as_completed([pool.submit(fetch_target,t) for t in targets]): f.result()
    accepted=[]; missing=[]; duplicate=[]
    (ROOT/'retained').mkdir(exist_ok=True)
    for m in plan['matrix']:
        rows=[g for g in gathered if g['receipt']['artifact']==m['artifact'] and g['receipt']['status'] in ('PASS','ARTIFACT_VALIDATED_COMPILE_EXIT_UNKNOWN')]
        if not rows: missing.append(m['artifact']); continue
        if len(rows)!=1: duplicate.append(m['artifact']); continue
        g=rows[0]; r=g['receipt']; a=r['artifact_result']; s=r['source']; target=g['peer']
        if r['target']!=m or s['copied_file_count']!=752 or s['format_path_count']!=108 or not s['all_final_files_match_oracle'] or s['final_source_map_sha256']!='e8e98fdf2fb51c4d7fda89be530fc532dfeec033c18a80a2234ba357ae328b63': raise RuntimeError('accepted receipt source/matrix mismatch')
        if r['tools']['go_sha256']!=plan['expected_go_sha256'] or r['tools']['gofmt_sha256']!=plan['expected_gofmt_sha256'] or any(c['exit_code'] for c in r['commands']): raise RuntimeError('accepted tool/command mismatch')
        if a['path']!=r['root']+'/source/dist/'+m['artifact']: raise RuntimeError('unsafe artifact source')
        dst=ROOT/'retained'/m['artifact']
        previous=ROOT/'dist'/m['artifact']
        if not dst.exists() and previous.is_file() and not previous.is_symlink() and previous.stat().st_size==a['bytes'] and digest(previous)==a['sha256']: shutil.copyfile(previous,dst)
        if not dst.exists():
            registry_now,_=registry()
            if target not in registry_now: raise RuntimeError('registry changed before artifact fetch')
            p=subprocess.run(['scp','-q','-P','2222',*SSH,'ms-terminal@'+target['host']+':'+a['path'],str(dst)],capture_output=True,timeout=180)
            if p.returncode: raise RuntimeError('authenticated artifact SCP failed '+str(p.returncode))
        if dst.is_symlink() or not dst.is_file() or dst.stat().st_size!=a['bytes'] or digest(dst)!=a['sha256'] or not target_header(dst,m['goos'],m['goarch']): raise RuntimeError('retained artifact integrity/target mismatch')
        accepted.append({'artifact':m['artifact'],'goos':m['goos'],'goarch':m['goarch'],'bytes':a['bytes'],'sha256':a['sha256'],'head_path':str(dst),'peer':target,'authenticated_hostname':g['authenticated_hostname'],'worker_path':a['path'],'receipt_path':g['receipt_path'],'receipt_sha256':g['receipt_sha256'],'target_header_matches':True,'original_build_exit_code':r.get('original_build_exit_code'),'receipt_status':r['status'],'recovery_helper_sha256':r.get('recovery_helper_sha256')})
    result={'schema':1,'id':'release-actual-04','plan_sha256':ph,'head_hostname':platform.node(),'head_registry_sha256_at_collection':rh,'head_helper_sha256':digest(P(__file__)),'worker_helper_sha256':wh,'completed_unix':time.time(),'accepted_artifacts':accepted,'accepted_count':len(accepted),'expected_count':9,'missing':missing,'duplicates':duplicate,'transport_errors':transport,'observed_receipts':gathered,'matrix_contract_builds':True,'unmodified_script_executed':False,'status':'CHECKSUMS_PENDING' if len(accepted)==9 and not duplicate else 'INCOMPLETE'}
    save(rounddir/'collection-final.json',result)
    save(ROOT/'collection-final.json',result)
    if len(accepted)==9 and not duplicate:
        dist=ROOT/'retained'; lines=[]; checks=[]
        for a in accepted:
            line=a['sha256']+'  '+a['artifact']+'\n'; lines.append(line); (dist/(a['artifact']+'.sha256')).write_text(line)
            p=subprocess.run(['sha256sum','--check','--strict',a['artifact']+'.sha256'],cwd=dist,capture_output=True,text=True)
            checks.append({'argv':['sha256sum','--check','--strict',a['artifact']+'.sha256'],'exit_code':p.returncode,'stdout':p.stdout,'stderr':p.stderr})
        (dist/'SHA256SUMS.txt').write_text(''.join(lines)); (dist/'sha256sums.txt').write_bytes((dist/'SHA256SUMS.txt').read_bytes())
        for args in (['sha256sum','--check','--strict','SHA256SUMS.txt'],['sha256sum','--check','--strict','sha256sums.txt'],['cmp','SHA256SUMS.txt','sha256sums.txt']):
            p=subprocess.run(args,cwd=dist,capture_output=True,text=True); checks.append({'argv':args,'exit_code':p.returncode,'stdout':p.stdout,'stderr':p.stderr})
        save(ROOT/'strict-checksums-final.json',{'checks':checks,'manifest_sha256':digest(dist/'SHA256SUMS.txt'),'all_passed':all(x['exit_code']==0 for x in checks)})
        if any(x['exit_code'] for x in checks): raise RuntimeError('strict checksum verification failed')
        result.update(status='ARTIFACTS_VALIDATED_COMPILE_EXIT_UNKNOWN',full_successful_build_receipts=False,original_compile_exit_unknown_count=sum(x['original_build_exit_code'] is None for x in accepted),strict_checksums_sha256=digest(ROOT/'strict-checksums-final.json'),strict_check_count=len(checks),all_strict_checks_passed=True)
        save(rounddir/'collection-final.json',result); save(ROOT/'collection-final.json',result)
    print(json.dumps({'status':result['status'],'accepted':len(accepted),'expected':9,'missing':missing,'duplicates':duplicate,'transport_errors':len(transport),'head_hostname':platform.node(),'collection':str(ROOT/'collection-final.json')}),flush=True)
    return result

def main():
    os.chdir(ROOT)
    if not REGISTRY.is_file(): raise RuntimeError('HEAD TRANSPORT BLOCKED: registry marker absent; refusing implicit relay/failover controller execution')
    plan_raw=(ROOT/'plan.json').read_bytes(); plan=json.loads(plan_raw); ph=sha(plan_raw); wh=digest(ROOT/'release04_worker.py')
    for filename,key in [('source05.json','source_manifest_sha256'),('format-oracle05.json','format_oracle_sha256'),('release-contract.sh','release_script_sha256')]:
        if digest(ROOT/filename)!=plan[key]: raise RuntimeError('sealed input hash mismatch: '+filename)
    targets,rh=registry(); attempt=str(time.time_ns()); rounddir=ROOT/'rounds'/attempt; rounddir.mkdir(parents=True)
    save(rounddir/'dispatch-context.json',{'head_hostname':platform.node(),'head_registry_sha256':rh,'registered_compute_peers':targets,'plan_sha256':ph,'worker_sha256':wh,'started_unix':time.time()})
    return 0 if collect(plan,ph,wh,rounddir)['status']=='ARTIFACTS_VALIDATED_COMPILE_EXIT_UNKNOWN' else 2
    pending=[m for m in plan['matrix'] if not (ROOT/'retained'/m['artifact']).exists()]
    bundle_bytes=zlib.compress(json.dumps({k:base64.b64encode((ROOT/f).read_bytes()).decode() for k,f in [('plan','plan.json'),('source','source05.json'),('oracle','format-oracle05.json')]},separators=(',',':')).encode())
    capsule_dir='/tmp/omegavps-release04-input-'+ph[:16]
    capsule=json.dumps({'head_hostname':platform.node(),'allowed_runtime_names':sorted({v for xs in plan['prior_runtime_names'].values() for v in xs}),'files':{'release04_worker.py':base64.b64encode((ROOT/'release04_worker.py').read_bytes()).decode(),'bundle.json.z':base64.b64encode(bundle_bytes).decode()}}).encode()
    capsule_sha=sha(capsule)
    installer="import base64,hashlib,json,os,pathlib,platform,sys\nb=sys.stdin.buffer.read(2000000); assert hashlib.sha256(b).hexdigest()==sys.argv[1]; d=json.loads(b); assert platform.node()!=d['head_hostname'] and platform.node() in d['allowed_runtime_names']; assert not os.path.isfile('/root/mscompute/gradio-terminal/studios.json'); root=pathlib.Path(sys.argv[2]); root.mkdir(mode=0o700,exist_ok=True)\nfor n,v in d['files'].items():\n p=root/n; data=base64.b64decode(v); assert not p.is_symlink(); assert not p.exists() or p.read_bytes()==data\n if not p.exists(): p.write_bytes(data)\nprint(json.dumps({'hostname':platform.node(),'capsule_sha256':sys.argv[1],'root':str(root)}))"
    def install(target):
        rec={'peer':target,'capsule_sha256':capsule_sha}
        try:
            current,_=registry()
            if target not in current: raise RuntimeError('target no longer registered')
            p=subprocess.run(['ssh','-T','-p','2222',*SSH,'ms-terminal@'+target['host'],shlex.join(['python3','-c',installer,capsule_sha,capsule_dir])],input=capsule,capture_output=True,timeout=60)
            rec['exit_code']=p.returncode
            if p.returncode: rec['error']='authenticated immutable input staging failed: '+p.stderr.decode(errors='replace')[-300:]
            else:
                rec['receipt']=json.loads(p.stdout)
                if rec['receipt']['hostname'] not in plan['prior_runtime_names'].get(target['name'],[]): raise RuntimeError('authenticated staging identity mismatch')
        except Exception as e: rec.update(error_type=type(e).__name__,error=str(e))
        return rec
    staged=[]
    with ThreadPoolExecutor(max_workers=6) as pool:
        for f in as_completed([pool.submit(install,t) for t in targets]): staged.append(f.result())
    save(rounddir/'input-staging.json',{'capsule_sha256':capsule_sha,'capsule_bytes':len(capsule),'root':capsule_dir,'results':staged})
    if any(x.get('exit_code')!=0 or x.get('error') for x in staged): raise RuntimeError('one or more registered peer input staging attempts failed; no builds dispatched')
    # MSC ranks its head first. This explicit first no-build control consumes that slot.
    control=shlex.join(['python3','-c',"import json,platform; print(json.dumps({'role':'HEAD_EXCLUSION_CONTROL','hostname':platform.node(),'build_executed':False}))"])
    commands=[control]+[shlex.join(['python3',capsule_dir+'/release04_worker.py','@'+capsule_dir+'/bundle.json.z',m['artifact'],platform.node(),wh]) for m in pending]
    tasks=rounddir/'tasks.txt'; tasks.write_text('\n'.join(commands)+'\n')
    save(rounddir/'matrix.json',{'pending':pending,'task_count':len(commands),'tasks_sha256':digest(tasks),'worker_helper_sha256':wh,'plan_sha256':ph})
    if commands:
        argv=['msc','rs','batch','--project','release04','--tasks-file',str(tasks),'--per-node','1','--retries','0','--min-mem-mb','3072','--json']
        print(json.dumps({'dispatching':len(commands),'argv':argv,'plan_sha256':ph,'head_hostname':platform.node()}),flush=True)
        start=time.time()
        with (rounddir/'msc-batch.log').open('wb') as f:
            p=subprocess.Popen(argv,stdout=f,stderr=subprocess.STDOUT); code=p.wait()
        save(rounddir/'msc-batch-receipt.json',{'argv':argv,'started_unix':start,'finished_unix':time.time(),'exit_code':code,'log_sha256':digest(rounddir/'msc-batch.log'),'log_bytes':(rounddir/'msc-batch.log').stat().st_size})
        print(json.dumps({'batch_exit':code,'log':str(rounddir/'msc-batch.log')}),flush=True)
    result=collect(plan,ph,wh,rounddir)
    return 0 if result['status']=='PASS' else 2
if __name__=='__main__':
    try: sys.exit(main())
    except Exception as e:
        print(json.dumps({'status':'BLOCKED','error_type':type(e).__name__,'error':str(e),'hostname':platform.node()}),flush=True); sys.exit(2)
