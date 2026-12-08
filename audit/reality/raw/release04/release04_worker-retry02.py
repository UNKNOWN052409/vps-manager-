"""Owned release04 matrix builder. Never builds on head or edits shared source."""
import base64, fcntl, hashlib, json, os, pathlib, platform, re, signal, stat, subprocess, sys, time, traceback, zlib
from fractions import Fraction
P=pathlib.Path

def sha(b): return hashlib.sha256(b).hexdigest()
def digest(p):
    h=hashlib.sha256()
    with open(p,'rb') as f:
        for b in iter(lambda:f.read(1024*1024),b''): h.update(b)
    return h.hexdigest()
def save(p,v): p.write_text(json.dumps(v,indent=2,sort_keys=True)+'\n')
def decode_mount(s): return re.sub(r'\\([0-7]{3})',lambda m:chr(int(m[1],8)),s)
def resources():
    mem={}
    for line in P('/proc/meminfo').read_text().splitlines():
        k,_,v=line.partition(':')
        if k in ('MemTotal','MemAvailable'): mem[k]=int(v.split()[0])*1024
    membership=[]
    for line in P('/proc/self/cgroup').read_text().splitlines():
        _,controllers,path=line.split(':',2); membership.append((controllers.split(',') if controllers else [],path))
    mounts=[]
    for line in P('/proc/self/mountinfo').read_text().splitlines():
        a,b=line.split(' - ',1); x=a.split(); y=b.split()
        if y[0] in ('cgroup','cgroup2'): mounts.append((y[0],decode_mount(x[3]),decode_mount(x[4]),set(y[2].split(','))))
    result={'affinity_cpus':len(os.sched_getaffinity(0)),'host_memory_bytes':mem,'samples':[],'uncertainty':['hidden ancestors outside visible mounts UNKNOWN','visible ceilings do not prove dedicated ownership or reservation']}
    cpus=[Fraction(result['affinity_cpus'])]; remaining=[mem['MemAvailable']]; limits=[mem['MemTotal']]
    for controller in ('cpu','memory'):
        candidates=[]
        for ctrls,path in membership:
            for fs,root,mount,opts in mounts:
                if not ((fs=='cgroup2' and not ctrls) or (fs=='cgroup' and controller in ctrls and controller in opts)): continue
                # No fabricated fallback for unresolved namespace paths.
                if path==root: rel=''
                elif root=='/' and path.startswith('/'): rel=path[1:]
                elif path.startswith(root.rstrip('/')+'/'): rel=path[len(root):].lstrip('/')
                else: continue
                leaf=P(mount)/rel
                candidates.append((len(root),fs,root,P(mount),leaf))
        if not candidates: raise RuntimeError('no resolvable visible '+controller+' mount')
        _,fs,root,mount,leaf=max(candidates,key=lambda v:v[0])
        dirs=[leaf]; current=leaf
        while current!=mount:
            current=current.parent
            if not current.is_relative_to(mount): raise RuntimeError('ancestor escapes visible mount')
            dirs.append(current)
        for d in dirs:
            row={'controller':controller,'filesystem':fs,'mount_root':root,'mountpoint':str(mount),'directory':str(d),'hidden_ancestors':root!='/'}
            if controller=='cpu':
                if fs=='cgroup2':
                    text=(d/'cpu.max').read_text().strip(); q,p=text.split(); row['raw']=text
                    if q!='max':
                        quota=Fraction(int(q),int(p)); cpus.append(quota); row['quota_cpu_millis']=int(quota*1000)
                else:
                    q=int((d/'cpu.cfs_quota_us').read_text()); p=int((d/'cpu.cfs_period_us').read_text()); row.update(quota_us=q,period_us=p)
                    if q>=0:
                        quota=Fraction(q,p); cpus.append(quota); row['quota_cpu_millis']=int(quota*1000)
            else:
                name='memory.max' if fs=='cgroup2' else 'memory.limit_in_bytes'
                used='memory.current' if fs=='cgroup2' else 'memory.usage_in_bytes'
                text=(d/name).read_text().strip(); row['raw_limit']=text
                if text!='max' and int(text)<(1<<60):
                    limit=int(text); usage=int((d/used).read_text()); limits.append(limit); remaining.append(max(0,limit-usage)); row.update(limit_bytes=limit,usage_bytes=usage)
            result['samples'].append(row)
    result.update(visible_cpu_ceiling_millis=int(min(cpus)*1000),visible_memory_ceiling_bytes=min(limits),observed_memory_remaining_bytes=min(remaining))
    if result['visible_cpu_ceiling_millis']<2000: raise RuntimeError('visible CPU ceiling below p2')
    if result['observed_memory_remaining_bytes']<2*1024**3: raise RuntimeError('observed memory remaining below 2 GiB')
    return result

def main():
    bundle_bytes=P(sys.argv[1][1:]).read_bytes() if sys.argv[1].startswith('@') else base64.b64decode(sys.argv[1])
    bundle=json.loads(zlib.decompress(bundle_bytes)); artifact=sys.argv[2]; head=sys.argv[3]; worker_sha=sys.argv[4]
    plan_raw=base64.b64decode(bundle['plan']); plan=json.loads(plan_raw); ph=sha(plan_raw)
    item=next(v for v in plan['matrix'] if v['artifact']==artifact)
    root=P('/tmp/omegavps-release04-'+ph[:16]+'-'+artifact+'-retry02')
    root.mkdir(mode=0o700,exist_ok=False)
    receipt={'schema':1,'id':'release-actual-04','artifact':artifact,'target':item,'hostname':platform.node(),'started_unix':time.time(),'root':str(root),'plan_sha256':ph,'worker_helper_sha256':worker_sha,'status':'BLOCKED','commands':[],'script_invoked':False,'scope':'matrix contract compile only; no artifact execution, signing, installation, publication or deployment'}
    locks=[]
    try:
        if platform.node()==head or os.path.isfile('/root/mscompute/gradio-terminal/studios.json'): raise RuntimeError('head execution explicitly prohibited')
        known={x for xs in plan['prior_runtime_names'].values() for x in xs}
        if platform.node() not in known: raise RuntimeError('runtime identity is outside source05 registered runtime observations')
        for filename in ('/tmp/omegavps-elastic-slot-'+str(os.getuid())+'.lock','/tmp/omegavps-release04-'+str(os.getuid())+'.lock'):
            fd=os.open(filename,os.O_CREAT|os.O_RDWR|os.O_NOFOLLOW,0o600); locks.append(fd); fcntl.flock(fd,fcntl.LOCK_EX|fcntl.LOCK_NB)
        busy=[]
        for proc in P('/proc').iterdir():
            if not proc.name.isdigit() or int(proc.name)==os.getpid(): continue
            try:
                words=(proc/'cmdline').read_bytes().split(b'\0'); names=[os.path.basename(x.decode(errors='replace')) for x in words[:3] if x]
                if any(n in ('go','gofmt','run_source_job.py','elastic_ssh.py') or n.startswith(('nexus-server-','sentry-agent-')) for n in names): busy.append({'pid':int(proc.name),'program':names[0] if names else ''})
            except (OSError,ValueError): pass
        if busy: receipt['busy_processes']=busy; raise RuntimeError('critical/build process already active; peer excluded')
        receipt['resources']=resources()
        go=P.home()/'.cache/codex-go-1.26.3/go/bin/go'; gofmt=go.with_name('gofmt')
        receipt['tools']={'go':str(go),'go_sha256':digest(go),'gofmt':str(gofmt),'gofmt_sha256':digest(gofmt)}
        if receipt['tools']['go_sha256']!=plan['expected_go_sha256'] or receipt['tools']['gofmt_sha256']!=plan['expected_gofmt_sha256']: raise RuntimeError('cached toolchain hash mismatch')
        src_raw=base64.b64decode(bundle['source']); oracle_raw=base64.b64decode(bundle['oracle'])
        if sha(src_raw)!=plan['source_manifest_sha256'] or sha(oracle_raw)!=plan['format_oracle_sha256']: raise RuntimeError('source/oracle packet hash mismatch')
        src=json.loads(src_raw); oracle=json.loads(oracle_raw); originals=src['source_sha256']; finals=oracle['final_source_sha256']
        if set(originals)!=set(finals) or len(finals)!=752: raise RuntimeError('source denominator mismatch')
        base=P(plan['source_base']); manifest=json.loads((base/'snapshot-manifest.json').read_text())
        if manifest['archive_sha256']!=plan['source_archive_sha256'] or manifest['files']!=originals: raise RuntimeError('frozen source manifest mismatch')
        tree=root/'source'; tree.mkdir(); original_count=final_count=0
        for relative,expected in originals.items():
            rel=P(relative)
            if rel.is_absolute() or '..' in rel.parts: raise RuntimeError('unsafe frozen source path')
            inp=base/rel
            if not inp.resolve().is_relative_to(base.resolve()) or inp.is_symlink() or not inp.is_file(): raise RuntimeError('unsafe frozen source input '+relative)
            data=inp.read_bytes(); actual=sha(data)
            if actual not in (expected,finals[relative]): raise RuntimeError('source differs from both original05 and oracle05: '+relative)
            original_count+=actual==expected; final_count+=actual==finals[relative]
            out=tree/rel; out.parent.mkdir(parents=True,exist_ok=True); out.write_bytes(data)
        env=os.environ.copy()
        for k in ('GOFLAGS','GOWORK','CGO_ENABLED','GOOS','GOARCH','GOROOT','GOENV'): env.pop(k,None)
        env.update(GOFLAGS='-p=2',GOMAXPROCS='2',GOTOOLCHAIN='local',GOPROXY='https://proxy.golang.org',GOSUMDB='sum.golang.org',GOENV='off',PATH=str(go.parent)+':'+env.get('PATH',''))
        def run(label,argv,cwd,timeout=900,custom_env=None):
            start=time.time(); log=root/(label+'.log')
            with log.open('wb') as f:
                p=subprocess.Popen(argv,cwd=cwd,env=custom_env or env,stdout=f,stderr=subprocess.STDOUT,start_new_session=True)
                try: code=p.wait(timeout=timeout)
                except subprocess.TimeoutExpired:
                    os.killpg(p.pid,signal.SIGTERM)
                    try: p.wait(timeout=5)
                    except subprocess.TimeoutExpired: os.killpg(p.pid,signal.SIGKILL); p.wait()
                    code=124
            record={'label':label,'argv':argv,'cwd':str(cwd),'started_unix':start,'finished_unix':time.time(),'exit_code':code,'log':str(log),'log_sha256':digest(log),'log_bytes':log.stat().st_size}; receipt['commands'].append(record)
            if code: raise RuntimeError(label+' exit '+str(code))
            return log.read_text(errors='replace')
        receipt['tools']['version']=run('go-version',[str(go),'version'],tree,30).strip()
        run('gofmt',[str(gofmt),'-w']+src['format_paths'],tree,90)
        measured={p:digest(tree/p) for p in sorted(finals)}
        if measured!=finals: raise RuntimeError('own formatted source differs from independent108 oracle')
        canon=json.dumps(measured,sort_keys=True,separators=(',',':')).encode()
        receipt['source']={'archive_sha256_reference':plan['source_archive_sha256'],'compressed_archive_rehashed':False,'source_manifest_sha256':sha(src_raw),'format_oracle_sha256':sha(oracle_raw),'copied_file_count':len(measured),'format_path_count':len(src['format_paths']),'final_source_map_sha256':sha(canon),'original_hash_matches':original_count,'final_hash_matches_before_format':final_count,'all_final_files_match_oracle':True}
        save(root/'final-source-map.json',measured)
        benv=env.copy(); benv.update(GOOS=item['goos'],GOARCH=item['goarch'])
        details=run('go-env',[str(go),'env','-json','GOVERSION','GOHOSTOS','GOHOSTARCH','GOOS','GOARCH','CGO_ENABLED','GOPATH','GOMODCACHE','GOCACHE','GOWORK','GOTOOLCHAIN','GOPROXY','GOSUMDB','CC','CXX','GOFLAGS','GOENV'],tree/item['module'],30,benv)
        receipt['environment']=json.loads(details)
        run('mod-verify',[str(go),'mod','verify'],tree/item['module'],180,benv)
        receipt['dependency_manifests']={p:finals[p] for p in finals if p.endswith(('go.mod','go.sum'))}
        output=tree/'dist'/artifact; output.parent.mkdir(exist_ok=True)
        flags='-s -w -X main.Version='+plan['version']+' -X main.BuildTime='+plan['build_time_utc']
        run('build',[str(go),'build','-ldflags='+flags,'-o','../dist/'+artifact,item['pkg']],tree/item['module'],900,benv)
        if output.is_symlink() or not output.is_file() or output.stat().st_size<=0: raise RuntimeError('missing/nonregular/empty binary')
        if {p:digest(tree/p) for p in sorted(finals)}!=finals: raise RuntimeError('source changed during build')
        receipt['artifact_result']={'path':str(output),'bytes':output.stat().st_size,'sha256':digest(output),'first_64_hex':output.read_bytes()[:64].hex()}
        receipt['build_info']=run('build-info',[str(go),'version','-m',str(output)],tree,30,benv)
        run('mod-verify-after-build',[str(go),'mod','verify'],tree/item['module'],180,benv)
        receipt['status']='PASS'
    except Exception as e:
        receipt['error_type']=type(e).__name__; receipt['error']=str(e)
    finally:
        receipt['finished_unix']=time.time(); save(root/'result.json',receipt)
        for fd in locks: os.close(fd)
    print(json.dumps({'artifact':artifact,'status':receipt['status'],'hostname':platform.node(),'receipt_path':str(root/'result.json'),'error':receipt.get('error')}),flush=True)
    return 0 if receipt['status']=='PASS' else 2
if __name__=='__main__': sys.exit(main())
