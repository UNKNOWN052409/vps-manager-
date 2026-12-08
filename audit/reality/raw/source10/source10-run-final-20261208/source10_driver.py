"""SOURCE10 sealed integration runner. Default inventory is inert; run needs main authorization."""
import argparse, base64, concurrent.futures, ctypes, datetime, fcntl, gzip, hashlib, importlib.util, io, json, os, platform, pwd, re, shutil, signal, subprocess, sys, tempfile, threading, time, uuid
from pathlib import Path, PurePosixPath
MAX_PACKET=268435456
HEX=re.compile(r'^[a-f0-9]{64}$')

def sha(data): return hashlib.sha256(data).hexdigest()
def canonical(value): return (json.dumps(value,separators=(',',':'),ensure_ascii=False)+'\n').encode()
def file_sha(path): return sha(Path(path).read_bytes())
def require(condition,message):
    if not condition: raise ValueError(message)
def writej(path,value):
    with Path(path).open('x',encoding='utf-8') as stream: json.dump(value,stream,indent=2,sort_keys=True); stream.write('\n')
def safe_rel(value):
    require(isinstance(value,str) and value and '\\' not in value and ':' not in value and '\x00' not in value and not value.startswith('/') and all(p not in ('','.','..') for p in value.split('/')),'UNSAFE_RELATIVE_PATH')
    return value

def validate_auth(auth,plan,inventory,now=None):
    now=time.time() if now is None else now
    require(auth.get('schema')==1 and auth.get('task')=='R46-SOURCE10-INTEGRATION' and auth.get('action')=='FREEZE_AND_VALIDATE' and auth.get('authorized') is True and auth.get('approved_by')=='main' and auth.get('quiescent') is True and bool(str(auth.get('authorization_ref','')).strip()),'MAIN_QUIESCENT_AUTHORIZATION_REQUIRED')
    issued=datetime.datetime.fromisoformat(auth['issued_at'].replace('Z','+00:00')).timestamp(); expires=datetime.datetime.fromisoformat(auth['expires_at'].replace('Z','+00:00')).timestamp()
    require(issued<=now+60 and expires>now and 0<expires-issued<=86400,'AUTHORIZATION_EXPIRED_OR_INVALID')
    require(auth.get('approved_inventory_sha256')==inventory and bool(HEX.fullmatch(inventory)),'INVENTORY_NOT_APPROVED')
    require(auth.get('max_concurrent_jobs')==plan.get('max_concurrent_jobs')==2 and auth.get('total_cpu_affinity')==plan.get('total_cpu_affinity')==2,'RESOURCE_LIMIT_MISMATCH')
    for name in ('R38','R42'):
        item=auth.get('prerequisites',{}).get(name,{})
        require(item.get('complete') is True and bool(HEX.fullmatch(str(item.get('receipt_sha256','')))),name+'_QUIESCENT_RECEIPT_REQUIRED')
        require(safe_rel(item.get('receipt_path','')).startswith('audit/reality/'),'UNSAFE_PREREQUISITE_RECEIPT')
    for name in ('plan_sha256','driver_sha256','worker_sha256','snapshot_tool_sha256','probe_sha256','go_sha256','bwrap_sha256'): require(bool(HEX.fullmatch(str(auth.get(name,'')))),'PINNED_TOOL_HASH_REQUIRED:'+name)
    for name in ('expected_head','probe_sha256','bwrap_sha256','go_version'): require(auth.get(name)==plan.get(name),'TOOLCHAIN_OR_HEAD_NOT_PINNED:'+name)
    require(str(auth.get('go_path','')).startswith('/') and str(auth.get('module_cache','')).startswith('/'),'ABSOLUTE_TOOLCHAIN_AND_CACHE_REQUIRED')

def decode_packet(compressed,manifest,auth_bytes,plan):
    require(len(compressed)<=64*1024*1024 and sha(compressed)==manifest['archive_sha256'],'ARCHIVE_HASH_OR_BOUND')
    with gzip.GzipFile(fileobj=io.BytesIO(compressed)) as stream: raw=stream.read(MAX_PACKET+1)
    require(len(raw)<=MAX_PACKET,'INFLATED_PACKET_BOUND')
    packet=json.loads(raw); require(packet.get('schema')==1 and packet.get('kind')=='SOURCE10_AUTHORIZED_SOURCE_PACKET','PACKET_SCHEMA')
    for key in ('authorization_sha256','inventory_sha256','source_closure_sha256'): require(packet[key]==manifest[key],'PACKET_BINDING:'+key)
    require(sha(auth_bytes)==packet['authorization_sha256'],'AUTHORIZATION_HASH')
    entries=packet['files']; require(isinstance(entries,dict) and set(entries)==set(manifest['source_files']) and len(entries)==manifest['source_file_count']<=min(10000,plan['max_files']),'SOURCE_LIST_MISMATCH')
    require(len({p.lower() for p in entries})==len(entries),'CASE_COLLISION')
    decoded={}; total=0
    for rel,encoded in entries.items():
        safe_rel(rel); require(isinstance(encoded,str) and len(encoded)<=plan['max_file_bytes']*2,'BASE64_BOUND')
        data=base64.b64decode(encoded,validate=True); total+=len(data)
        require(len(data)<=plan['max_file_bytes'] and total<=plan['max_total_bytes'],'SOURCE_SIZE_BOUND')
        require(sha(data)==manifest['source_files'][rel],'SOURCE_HASH:'+rel); decoded[rel]=data
    require(total==manifest['source_bytes'],'SOURCE_BYTE_COUNT')
    require(sha(canonical(sorted(manifest['source_files'].items())))==manifest['source_closure_sha256'],'CLOSURE_HASH')
    require(sha(canonical(sorted(entries)))==manifest['inventory_sha256'],'INVENTORY_HASH')
    for rel,digest in plan['preserved_test_files'].items(): require(manifest['source_files'].get(rel)==digest,'R25_TEST_BYTES_CHANGED:'+rel)
    auth=json.loads(auth_bytes)
    for key,rel in [('driver_sha256','scripts/reality/source10_driver.py'),('worker_sha256','scripts/reality/source10_worker.py'),('snapshot_tool_sha256','scripts/reality/source10_snapshot.mjs'),('probe_sha256','scripts/reality/infrastructure_probe.py')]: require(sha(decoded[rel])==auth[key],'SEALED_HELPER_MISMATCH:'+rel)
    for name in ('R38','R42'):
        item=manifest['coordination'][name]; expected=auth['prerequisites'][name]
        require(item['path']==expected['receipt_path'] and item['sha256']==expected['receipt_sha256']==sha(base64.b64decode(item['bytes'],validate=True)),'COORDINATION_RECEIPT_MISMATCH:'+name)
    return decoded

def parse_go_summary(listed,observed,required_roots=()):
    expected=set(listed); roots=observed.get('roots',{}); missing=sorted(expected-set(roots)); skipped=sorted(k for k,v in roots.items() if v=='skip')
    required=set(required_roots); seen_names={k.split('::',1)[-1]:v for k,v in roots.items()}
    missing_required=sorted(required-set(seen_names)); bad_required=sorted(k for k in required if k in seen_names and seen_names[k]!='pass')
    counts={status:sum(value==status for value in roots.values()) for status in ('pass','fail','skip')}
    return {'expected_root_denominator':len(expected),'observed_root_denominator':len(roots),'root_counts':counts,'missing_roots':missing,'skipped_roots':skipped,'missing_required_roots':missing_required,'nonpassing_required_roots':bad_required,'named_test_denominator':observed.get('named_test_denominator',0),'named_test_counts':observed.get('named_test_counts',{}),'complete':bool(expected) and not missing and not missing_required and not bad_required and not counts['fail']}

def launch_only(config_path):
    config=json.loads(Path(config_path).read_text()); parent=os.getppid(); account=pwd.getpwnam('nobody')
    require(account.pw_uid>0 and account.pw_gid>0,'UNPRIVILEGED_ACCOUNT_REQUIRED')
    os.umask(0o077); os.setgroups([]); os.setresgid(account.pw_gid,account.pw_gid,account.pw_gid); os.setresuid(account.pw_uid,account.pw_uid,account.pw_uid)
    os.sched_setaffinity(0,set(config['cpus']))
    libc=ctypes.CDLL(None,use_errno=True)
    require(libc.prctl(1,signal.SIGKILL,0,0,0)==0 and libc.prctl(38,1,0,0,0)==0,'PDEATHSIG_NO_NEW_PRIVS_GATE')
    fields=dict(line.split(':',1) for line in Path('/proc/self/status').read_text().splitlines() if ':' in line)
    require(os.getuid()!=0 and not os.getgroups() and int(fields['CapEff'],16)==int(fields['CapPrm'],16)==0 and os.getppid()==parent,'ROOTLESS_LAUNCH_GATE')
    os.execve(config['argv'][0],config['argv'],config['env'])

def bind_system(command):
    for directory in ('/usr','/bin','/sbin','/lib','/lib64'):
        item=Path(directory)
        if item.is_symlink(): command+=['--symlink',os.readlink(item),directory]
        elif item.is_dir(): command+=['--ro-bind',directory,directory]
    command+=['--dir','/etc']
    for name in ('/etc/ld.so.cache','/etc/os-release'):
        if Path(name).is_file(): command+=['--ro-bind',name,name]
    return command

class Runner:
    def __init__(self,root,stage,source,auth,plan,cpus,probe):
        self.root,self.stage,self.source,self.auth,self.plan,self.cpus,self.probe=root,stage,source,auth,plan,cpus,probe
        self.results={}; self.active={}; self.guard=threading.Lock(); self.started=time.monotonic()
        self.jobs=stage/'jobs'; self.jobs.mkdir(mode=0o755); self.exports=root/'jobs'; self.exports.mkdir()
        self.runners=stage/'runner'; self.runners.mkdir(mode=0o755)
        for name in ('source10_worker.py','infrastructure_probe.py'): shutil.copyfile(source/'scripts/reality'/name,self.runners/name)
        self.cache=stage/'gocache'; self.cache.mkdir(); self.own(self.cache)
        self.hosts=stage/'hosts'; self.hosts.write_text('127.0.0.1 localhost\n::1 localhost\n'); self.hosts.chmod(0o444)
        self.nss=stage/'nsswitch.conf'; self.nss.write_text('hosts: files\n'); self.nss.chmod(0o444)
        self.artifacts=stage/'artifacts'; self.artifacts.mkdir(mode=0o755)
        self.account=pwd.getpwnam('nobody')
    def own(self,item):
        account=pwd.getpwnam('nobody'); os.chown(item,account.pw_uid,account.pw_gid); item.chmod(0o700)
    def namespace(self,work):
        cmd=['/usr/bin/bwrap','--unshare-user','--unshare-net','--unshare-pid','--unshare-ipc','--unshare-uts','--cap-drop','ALL','--die-with-parent','--tmpfs','/']
        bind_system(cmd)
        cmd+=['--ro-bind',str(self.hosts),'/etc/hosts','--ro-bind',str(self.nss),'/etc/nsswitch.conf','--proc','/proc','--dev','/dev','--tmpfs','/tmp','--dir','/run','--dir','/sys','--ro-bind',str(self.source),'/source','--ro-bind',str(self.runners),'/runner','--bind',str(work),'/work','--bind',str(self.cache),'/gocache','--ro-bind',str(Path(self.auth['go_path']).resolve().parent.parent),'/toolchain','--ro-bind',str(Path(self.auth['module_cache']).resolve()),'/gomod','--ro-bind',str(self.artifacts),'/artifacts','--chdir','/work','--clearenv']
        env={'PATH':'/toolchain/bin:/usr/local/bin:/usr/bin:/bin','HOME':'/work/home','TMPDIR':'/work/tmp','LANG':'C','LC_ALL':'C','PYTHONDONTWRITEBYTECODE':'1','GOMAXPROCS':'2','GOFLAGS':'-mod=readonly -p=2','GOTOOLCHAIN':'local','GOPROXY':'off','GOSUMDB':'sum.golang.org','GONOSUMDB':'','GOPRIVATE':'','GOWORK':'/source/go.work','GOMODCACHE':'/gomod','GOCACHE':'/gocache','GOPATH':'/work/go','GOROOT':'/toolchain','CGO_ENABLED':'0','GOOS':'linux','GOARCH':'amd64'}
        for key,value in env.items(): cmd+=['--setenv',key,value]
        cmd+=[str(Path(sys.executable).resolve()),'/runner/source10_worker.py','/work/job.json']; return cmd
    def supervise(self,job_id,argv,work,seconds,env=None):
        require(time.monotonic()-self.started<self.plan['deadlines']['driver_seconds'],'DRIVER_DEADLINE')
        config=work/'launch.json'; writej(config,{'argv':argv,'cpus':self.cpus,'env':env or {'PATH':'/usr/local/bin:/usr/bin:/bin','LANG':'C','PYTHONDONTWRITEBYTECODE':'1'}})
        process=subprocess.Popen([sys.executable,str(Path(__file__).resolve()),'_launch',str(config)],stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.PIPE,start_new_session=True)
        with self.guard: self.active[job_id]=process
        buffers=[bytearray(),bytearray()]; overflow=threading.Event(); limit=self.plan['deadlines']['output_bytes_per_stream']
        def drain(index,stream):
            while True:
                block=stream.read1(4096)
                if not block: return
                room=max(0,limit-len(buffers[index])); buffers[index].extend(block[:room])
                if len(block)>room: overflow.set()
        threads=[threading.Thread(target=drain,args=(i,s),daemon=True) for i,s in enumerate((process.stdout,process.stderr))]
        for thread in threads: thread.start()
        deadline=time.monotonic()+seconds; expired=False
        while process.poll() is None:
            if overflow.is_set() or time.monotonic()>deadline: expired=True; break
            time.sleep(0.05)
        output=work/'outer-logs'; output.mkdir()
        for phase in ('before_process_cleanup','after_process_reap'):
            if phase=='after_process_reap':
                for sig in (signal.SIGTERM,signal.SIGKILL):
                    try: os.killpg(process.pid,sig)
                    except ProcessLookupError: pass
                    try: process.wait(timeout=3)
                    except subprocess.TimeoutExpired: continue
                for thread in threads: thread.join(timeout=3)
            directory=output/phase; directory.mkdir()
            for name,data in zip(('stdout','stderr'),buffers): (directory/(name+'.log')).write_bytes(self.probe.sanitize_process_log(bytes(data)))
        with self.guard: self.active.pop(job_id,None)
        return {'returncode':process.returncode,'namespace_or_launcher_reaped':process.poll() is not None,'pipes_reaped':not any(t.is_alive() for t in threads),'deadline_or_output_bound_hit':expired,'output_overflow':overflow.is_set()}
    def job(self,definition,argv,suffix='',seconds=None):
        job_id=definition['id']+suffix; work=self.jobs/job_id; work.mkdir(); self.own(work)
        for name in ('home','tmp'): (work/name).mkdir(); self.own(work/name)
        writej(work/'job.json',{'id':job_id,'argv':argv,'cwd':'/source/'+definition.get('module','scripts/reality'),'seconds':seconds or self.plan['deadlines']['test_seconds'],'output_limit':self.plan['deadlines']['output_bytes_per_stream'],'parent_netns':os.readlink('/proc/self/ns/net'),'parent_pidns':os.readlink('/proc/self/ns/pid')})
        supervisor=self.supervise(job_id,self.namespace(work),work,(seconds or self.plan['deadlines']['test_seconds'])+20)
        worker_path=work/'worker-receipt.json'; receipt=json.loads(worker_path.read_text()) if worker_path.is_file() else {'status':'BLOCKED','blocker':'namespace worker produced no receipt'}
        receipt['supervisor']=supervisor; receipt['job']=job_id
        if supervisor['returncode']!=0 or supervisor['deadline_or_output_bound_hit']: receipt['status']='FAIL' if worker_path.exists() else 'BLOCKED'
        self.export_work(work,self.exports/job_id); writej(self.exports/job_id/'job-receipt.json',receipt)
        with self.guard: self.results[job_id]=receipt
        return receipt,work
    def export_work(self,work,destination):
        destination.mkdir(exist_ok=True)
        for name in ('job.json','worker-receipt.json'):
            if (work/name).is_file(): shutil.copyfile(work/name,destination/name)
        for name in ('logs','outer-logs','app-output'):
            if (work/name).is_dir(): shutil.copytree(work/name,destination/name,dirs_exist_ok=True)
        recovered=destination/'recovered-process-logs'; count=0
        for candidate in work.rglob('*.log'):
            if 'artifacts' in candidate.relative_to(work).parts and not candidate.is_symlink():
                count+=1; require(count<=128 and candidate.stat().st_size<=self.plan['deadlines']['output_bytes_per_stream'],'RECOVERY_LOG_BOUND')
                target=recovered/candidate.relative_to(work); target.parent.mkdir(parents=True,exist_ok=True); target.write_bytes(self.probe.sanitize_process_log(candidate.read_bytes()))
    def build(self,definition):
        argv=['/toolchain/bin/go','build','-trimpath','-buildvcs=false','-p=2','-o','/work/output',definition['package']]
        receipt,work=self.job(definition,argv,seconds=self.plan['deadlines']['build_seconds'])
        output=work/'output'
        if receipt['status']=='PASS' and output.is_file():
            data=output.read_bytes(); require(data[:4]==b'\x7fELF' and data[4:6]==b'\x02\x01' and int.from_bytes(data[18:20],'little')==62,'LINUX_AMD64_ELF_REQUIRED')
            retained=self.artifacts/definition['artifact']; retained.write_bytes(data); retained.chmod(0o555)
            target=self.root/'artifacts'/definition['artifact']; target.parent.mkdir(exist_ok=True); shutil.copyfile(retained,target); target.chmod(0o444)
            binding={'artifact':definition['artifact'],'path':str(target),'sha256':sha(data),'bytes':len(data),'compile_exit':receipt['returncode'],'compile_job':definition['id'],'argv':argv,'module':definition['module'],'go_sha256':self.auth['go_sha256'],'source_closure_sha256':self.auth['_closure'],'package_copy_performed':False}
            writej(self.root/'artifacts'/(definition['artifact']+'.provenance.json'),binding); receipt['artifact']=binding
        elif receipt['status']=='PASS': receipt['status']='FAIL'; receipt['error']='COMPILE_EXIT_ZERO_WITHOUT_ARTIFACT'
        return receipt
    def go_test(self,definition):
        flags=['-tags='+','.join(definition['tags'])] if definition.get('tags') else []
        base=['/toolchain/bin/go','test','-json','-count=1','-p=2','-parallel=2','-timeout=12m']+flags
        discovery,_=self.job(definition,base+['-list',definition['selection']]+definition['packages'],suffix='-discovery')
        actual,_=self.job(definition,base+['-run',definition['selection']]+definition['packages'])
        summary=parse_go_summary(discovery.get('go',{}).get('listed_tests',[]),actual.get('go',{}),definition.get('required_roots',[]))
        actual['test_summary']=summary
        if discovery['status']!='PASS' or not summary['complete']: actual['status']='FAIL'
        writej(self.exports/definition['id']/'test-denominators.json',summary); return actual
    def application(self):
        work=self.jobs/'application'; work.mkdir(); self.own(work)
        (work/'tmp').mkdir(); self.own(work/'tmp'); (work/'app-output').mkdir(); self.own(work/'app-output')
        manifest={'schema':1,'build_id':'source10-'+self.auth['_closure'],'source_files':self.auth['_source_files'],'binaries':{name:{'sha256':file_sha(self.artifacts/artifact)} for name,artifact in [('nexus','source10-nexus-linux-amd64'),('sentry','source10-sentry-linux-amd64')]}}
        writej(work/'infra-build.json',manifest)
        app=work/'runapp.py'
        app.write_text("import importlib.util,json,os,sys\nfrom pathlib import Path\nb=Path(__file__).parent\nf=dict(x.split(':',1) for x in Path('/proc/self/status').read_text().splitlines() if ':' in x)\nassert os.getuid()!=0 and not os.getgroups() and int(f['CapEff'],16)==int(f['CapPrm'],16)==0\n(b/'app-output'/'rootless-launch.json').write_text(json.dumps({'uid':os.getuid(),'gid':os.getgid(),'groups':os.getgroups(),'CapEff':int(f['CapEff'],16),'CapPrm':int(f['CapPrm'],16),'cpu_affinity':sorted(os.sched_getaffinity(0))})+'\\n')\ns=importlib.util.spec_from_file_location('probe',sys.argv[1]);p=importlib.util.module_from_spec(s);s.loader.exec_module(p)\nsys.exit(p.main(sys.argv[2:]))\n")
        args=[str(Path(sys.executable).resolve()),str(app),str(self.runners/'infrastructure_probe.py'),'--nexus',str(self.artifacts/'source10-nexus-linux-amd64'),'--sentry',str(self.artifacts/'source10-sentry-linux-amd64'),'--manifest',str(work/'infra-build.json'),'--source-root',str(self.source),'--output',str(work/'app-output'/'evidence.json'),'--bwrap','/usr/bin/bwrap','--deadline',str(self.plan['deadlines']['application_seconds'])]
        env={'PATH':'/usr/local/bin:/usr/bin:/bin','HOME':str(work),'TMPDIR':str(work/'tmp'),'LANG':'C','GOMAXPROCS':'2','PYTHONDONTWRITEBYTECODE':'1'}
        supervisor=self.supervise('application',args,work,self.plan['deadlines']['application_seconds']+30,env)
        self.export_work(work,self.exports/'application')
        evidence=work/'app-output'/'evidence.json'; observed=json.loads(evidence.read_text()) if evidence.exists() else {}
        checks=observed.get('checks',{}); processes=observed.get('processes',[])
        logs=[event for event in observed.get('events',[]) if event.get('event')=='process_logs_persisted' and event.get('phase')=='before_process_cleanup']
        log_ok=True
        for event in logs:
            for item in event['streams'].values():
                file=Path(str(evidence)+'.logs')/safe_rel(item['path']); log_ok=log_ok and file.is_file() and file_sha(file)==item['sha256'] and file.stat().st_size==item['bytes']
        passed=observed.get('required_checks_passed') is True and observed.get('exit_code')==supervisor['returncode']==0 and len(checks)==21 and all(c.get('status')=='PASS' for c in checks.values()) and len(processes)==3 and all(p.get('group_gone') for p in processes) and len(logs)==3 and log_ok and observed.get('temporary_state_removed') is True
        result={'status':'PASS' if passed else 'FAIL','supervisor':supervisor,'passed':sum(c.get('status')=='PASS' for c in checks.values()),'denominator':21,'observed_checks':len(checks),'rootless_log_and_cleanup_gate':passed,'before_cleanup_log_stream_hashes_verified':log_ok,'processes_observed':len(processes),'evidence':'jobs/application/app-output/evidence.json'}
        writej(self.exports/'application'/'job-receipt.json',result); self.results['application']=result; return result
    def stop_all(self):
        with self.guard: active=list(self.active.values())
        for process in active:
            try: os.killpg(process.pid,signal.SIGKILL)
            except ProcessLookupError: pass
            try: process.wait(timeout=3)
            except subprocess.TimeoutExpired: pass

def run(root,authorization_sha256):
    root=Path(root).resolve(); require(root.name.startswith('source10-'),'UNIQUE_SOURCE10_RUN_STAGE_REQUIRED')
    lock=(root/'source10-active.lock').open('a'); fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
    require(not list(root.glob('attempt-*/integration-receipt.json')),'EXISTING_COMPLETED_ATTEMPT_RECOVER_BEFORE_RETRY')
    auth_bytes=(root/'authorization.json').read_bytes(); require(sha(auth_bytes)==authorization_sha256,'MAIN_AUTHORIZATION_SHA_REQUIRED')
    auth=json.loads(auth_bytes); plan_bytes=(root/'source10-plan.json').read_bytes(); plan=json.loads(plan_bytes); manifest=json.loads((root/'source10-manifest.json').read_bytes())
    validate_auth(auth,plan,manifest['inventory_sha256']); require(sha(plan_bytes)==auth['plan_sha256'],'PLAN_HASH')
    require(platform.node()==auth['expected_head'] and os.geteuid()==0,'AUTHENTICATED_EXPECTED_HEAD_REQUIRED')
    require(file_sha(__file__)==auth['driver_sha256'] and file_sha(root/'source10_worker.py')==auth['worker_sha256'],'STAGED_DRIVER_HASH')
    require(file_sha('/usr/bin/bwrap')==auth['bwrap_sha256'] and file_sha(auth['go_path'])==auth['go_sha256'],'TOOLCHAIN_HASH')
    decoded=decode_packet((root/'source10-packet.json.gz').read_bytes(),manifest,auth_bytes,plan)
    cpus=sorted(os.sched_getaffinity(0))[:2]; require(len(cpus)==2,'TWO_CPU_AFFINITY_REQUIRED'); os.sched_setaffinity(0,set(cpus))
    attempt=root/('attempt-'+time.strftime('%Y%m%dT%H%M%SZ',time.gmtime())+'-'+uuid.uuid4().hex[:8]); attempt.mkdir()
    receipt={'schema':1,'task':'R46-SOURCE10-INTEGRATION','status':'FAIL','started_unix':time.time(),'head':platform.node(),'authorization_sha256':authorization_sha256,'source_closure_sha256':manifest['source_closure_sha256'],'archive_sha256':manifest['archive_sha256'],'source_file_count':len(decoded),'cpus':cpus,'max_concurrent_jobs':2,'new_production_edits':0,'package_copy_performed':False,'attempt_path':str(attempt)}
    stage=None; runner=None; identity=None
    try:
        stage=Path(tempfile.mkdtemp(prefix='source10-integration-',dir='/tmp')); identity=(stage.stat().st_dev,stage.stat().st_ino); stage.chmod(0o755)
        source=stage/'source'; source.mkdir(mode=0o755)
        for rel,data in decoded.items():
            destination=source/safe_rel(rel); destination.parent.mkdir(parents=True,exist_ok=True); destination.write_bytes(data); destination.chmod(0o555 if destination.suffix in ('.sh','.py') else 0o444)
        spec=importlib.util.spec_from_file_location('source10_probe',source/'scripts/reality/infrastructure_probe.py'); probe=importlib.util.module_from_spec(spec); spec.loader.exec_module(probe)
        auth['_closure']=manifest['source_closure_sha256']; auth['_source_files']=manifest['source_files']
        runner=Runner(attempt,stage,source,auth,plan,cpus,probe)
        tool,_=runner.job({'id':'toolchain','module':'nexus'},['/toolchain/bin/go','version'],seconds=30)
        version=(runner.jobs/'toolchain'/'logs/after_process_reap/stdout.log').read_text().strip() if tool['status']=='PASS' else ''
        require(tool['status']=='PASS' and version=='go version '+auth['go_version'],'GO_VERSION_OR_CACHE_ACCESS_GATE')
        receipt['toolchain']={'go_version':version,'go_sha256':auth['go_sha256'],'bwrap_sha256':auth['bwrap_sha256'],'dependency_mode':'GOPROXY=off, GOTOOLCHAIN=local, -mod=readonly, supplied read-only module cache'}
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool: builds=list(pool.map(runner.build,plan['builds']))
        test_results=[]
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
            futures=[pool.submit(runner.go_test,job) for job in plan['go_tests']]
            py={'id':'python-contracts','module':'scripts/reality'}; futures.append(pool.submit(runner.job,py,[str(Path(sys.executable).resolve()),'-m','unittest','-v']+plan['python_tests']))
            node=shutil.which('node')
            if node: futures.append(pool.submit(runner.job,{'id':'npm-contracts','module':''},[str(Path(node).resolve()),'--test']+['/source/'+p for p in plan['node_tests']]))
            else: receipt['npm_blocker']='NODE_RUNTIME_UNAVAILABLE'
            for future in futures:
                value=future.result(); test_results.append(value[0] if isinstance(value,tuple) else value)
        required_builds={r.get('artifact',{}).get('artifact') for r in builds if r.get('status')=='PASS'}
        if {'source10-nexus-linux-amd64','source10-sentry-linux-amd64'}.issubset(required_builds): receipt['application']=runner.application()
        else: receipt['application']={'status':'BLOCKED','denominator':21,'reason':'required Nexus/Sentry compile did not produce verified artifacts'}
        for rel,digest in manifest['source_files'].items(): require(file_sha(source/rel)==digest,'SOURCE_MUTATED:'+rel)
        receipt['source_binding_after']=True; receipt['jobs']=runner.results
        receipt['status']='PASS' if all(b.get('status')=='PASS' for b in builds) and all(r.get('status')=='PASS' for r in test_results) and not receipt.get('npm_blocker') and receipt['application']['status']=='PASS' else 'FAIL'
    except BaseException as error: receipt['error']={'type':type(error).__name__,'message':str(error)[:2000]}
    finally:
        if runner:
            runner.stop_all()
            for work in runner.jobs.iterdir():
                if work.is_dir(): runner.export_work(work,runner.exports/work.name)
            receipt['jobs']=runner.results
        if stage:
            artifacts=[]
            for file in attempt.rglob('*'):
                if file.is_file() and not file.is_symlink(): artifacts.append({'path':file.relative_to(attempt).as_posix(),'bytes':file.stat().st_size,'sha256':file_sha(file)})
            writej(attempt/'artifacts-before-temporary-cleanup.json',{'files':artifacts,'temporary_stage_exists':stage.exists(),'exported_before_cleanup':True})
            current=stage.lstat(); require(stage.parent==Path('/tmp') and stage.name.startswith('source10-integration-') and not stage.is_symlink() and (current.st_dev,current.st_ino)==identity and shutil.rmtree.avoids_symlink_attacks,'TEMPORARY_CLEANUP_SCOPE_GATE')
            shutil.rmtree(stage); receipt['temporary_stage_removed']=not stage.exists()
        receipt['finished_unix']=time.time(); writej(attempt/'integration-receipt.json',receipt); print(json.dumps({'status':receipt['status'],'receipt':str(attempt/'integration-receipt.json'),'sha256':file_sha(attempt/'integration-receipt.json')}))
    return 0 if receipt['status']=='PASS' else 1

def main(argv=None):
    parser=argparse.ArgumentParser(description=__doc__); commands=parser.add_subparsers(dest='command',required=True)
    commands.add_parser('requirements'); running=commands.add_parser('run'); running.add_argument('--root',default=str(Path(__file__).resolve().parent)); running.add_argument('--authorization-sha256',required=True)
    args=parser.parse_args(argv)
    if args.command=='requirements': print(json.dumps({'state':'PREPARATION_ONLY','authorization_required':True,'prerequisites':['R38 quiescent receipt','R42 quiescent receipt','main explicit quiescent authorization','approved file inventory SHA256','pinned toolchain/cache paths and executable SHA256'],'max_concurrent_jobs':2,'total_cpu_affinity':2})); return 0
    return run(args.root,args.authorization_sha256)
if __name__=='__main__':
    if len(sys.argv)>1 and sys.argv[1]=='_launch': launch_only(sys.argv[2])
    else: sys.exit(main())
