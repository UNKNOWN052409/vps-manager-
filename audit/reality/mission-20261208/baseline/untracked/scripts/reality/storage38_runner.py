import base64,hashlib,json,os,pathlib,shutil,signal,socket,subprocess,sys,tempfile,time,traceback,zlib
h=lambda b:hashlib.sha256(b).hexdigest()
phase=sys.argv[1];packet=pathlib.Path('source-'+phase+'.json.z').read_bytes()
r={'task':'R38-STORAGE-ACKNOWLEDGMENTS','phase':phase,'node':socket.gethostname(),'packet_sha256':h(packet),'commands':[],'started_unix':time.time()}
if hasattr(os,'sched_getaffinity'):
 os.sched_setaffinity(0,sorted(os.sched_getaffinity(0))[:2]);r['affinity']=sorted(os.sched_getaffinity(0))
env=dict(os.environ,GOWORK='off',GOMAXPROCS='2',GOFLAGS='-p=2')
go=pathlib.Path.home()/'.cache/codex-go-1.26.3/go/bin/go';go=str(go) if go.exists() else shutil.which('go')
r['runner_sha256']=h(pathlib.Path(__file__).read_bytes());r['euid']=os.geteuid();r['env_overrides']={k:env[k] for k in ('GOWORK','GOMAXPROCS','GOFLAGS')}
files=json.loads(zlib.decompress(packet));root=None
try:
 with tempfile.TemporaryDirectory(prefix='storage38-'+phase+'-') as td:
  root=pathlib.Path(td);r['temporary_root']=td
  for rel,data in files.items():
   p=root/rel;p.parent.mkdir(parents=True,exist_ok=True);p.write_bytes(base64.b64decode(data))
  r['sources_before']={rel:h((root/rel).read_bytes()) for rel in files}
  def run(argv,cwd,label):
   started=time.time();p=subprocess.Popen(argv,cwd=cwd,env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True,start_new_session=True)
   timeout=False
   try:out,err=p.communicate(timeout=240)
   except subprocess.TimeoutExpired:
    timeout=True;os.killpg(p.pid,signal.SIGKILL);out,err=p.communicate()
   try:os.killpg(p.pid,0);gone=False
   except ProcessLookupError:gone=True
   c={'label':label,'argv':list(map(str,argv)),'cwd':str(cwd),'exit_code':p.returncode,'stdout':out,'stderr':err,'timeout':timeout,'leader_reaped':p.poll() is not None,'process_group_gone':gone,'duration_s':time.time()-started}
   events=[]
   for line in out.splitlines():
    try:
     event=json.loads(line)
     if isinstance(event,dict):events.append(event)
    except json.JSONDecodeError:pass
   cases=[e for e in events if e.get('Test') and e.get('Action') in ('pass','fail','skip')]
   c['outcomes']=[{'test':e['Test'],'action':e['Action']} for e in cases]
   c['counts']={scope:{action:sum(e['action']==action and (('/' not in e['test']) if scope=='roots' else ('/' in e['test'])) for e in c['outcomes']) for action in ('pass','fail','skip')} for scope in ('roots','subtests')}
   r['commands'].append(c);return c
  run([go,'version'],root,'toolchain')
  if phase.startswith('format'):
   r['formatted']={}
   for rel in sorted(files):
    if rel.endswith('.go') and ('/internal/storage/' in rel):
     c=run([str(pathlib.Path(go).with_name('gofmt')),str(root/rel)],root,'gofmt:'+rel)
     if c['exit_code']==0:r['formatted'][rel]=base64.b64encode(c['stdout'].encode()).decode()
  else:
   for module in ('nexus','sentry'):
    args=[go,'test','-json','-count=1','-timeout=180s','-p=2']
    if phase.startswith('red'):args+=['-run','^TestStorage38']
    if phase=='race':args+=['-race']
    run(args+['./internal/storage'],root/module,module)
  r['sources_after']={rel:h((root/rel).read_bytes()) for rel in files}
 r['temporary_root_absent']=not root.exists();r['observer_completed']=True
except BaseException as e:r['observer_error']=repr(e);r['traceback']=traceback.format_exc();r['temporary_root_absent']=root is None or not root.exists()
r['finished_unix']=time.time()
pathlib.Path('receipt-'+phase+'.json').write_text(json.dumps(r,sort_keys=True,indent=2))
print(json.dumps({'phase':phase,'completed':r.get('observer_completed'),'error':r.get('observer_error'),'commands':[{'label':c['label'],'exit_code':c['exit_code'],'counts':c['counts'],'failed':[e['test'] for e in c['outcomes'] if e['action']=='fail'],'stderr':c['stderr'][:1600]} for c in r['commands']],'cleanup':r.get('temporary_root_absent')}),flush=True)
sys.exit(0 if r.get('observer_completed') else 2)
