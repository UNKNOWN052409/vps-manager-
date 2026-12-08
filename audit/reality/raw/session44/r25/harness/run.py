import os,sys,json,time,shutil,hashlib,pwd,platform,subprocess,signal,tempfile,stat,base64,zlib
from pathlib import Path
ROOT=Path(__file__).resolve().parent
GO=Path('/tmp/fabric-audit-tools/go')
BWRAP=Path('/usr/bin/bwrap')
EXPECTED_BWRAP='523da3e7399044be5163aee6f57a77a6bef7454376e28f0a0627920bae1b76b6'
RUN='session25'
PACKET=Path('/tmp/session25-packet-20261208-v3')
MODS=Path('/tmp/session25-modules-20261208')
CACHE=Path('/tmp/session25-buildcache-20261208')

def sha(p):return hashlib.sha256(Path(p).read_bytes()).hexdigest()
def manifest(p):return {str(x.relative_to(p)).replace(os.sep,'/'):sha(x) for x in sorted(p.rglob('*')) if x.is_file()}
def dump(p,v):p.write_text(json.dumps(v,indent=2,sort_keys=True)+'\n')
def run(label,source,argv,timeout=600):
 account=pwd.getpwnam('nobody')
 work=Path(tempfile.mkdtemp(prefix='session25-'+label+'-',dir='/tmp'))
 for name in ['home','cache','tmp']:(work/name).mkdir()
 os.chown(work,account.pw_uid,account.pw_gid);work.chmod(0o700)
 for x in work.iterdir():os.chown(x,account.pw_uid,account.pw_gid)
 def drop():
  os.umask(0o077);os.setgroups([]);os.setresgid(account.pw_gid,account.pw_gid,account.pw_gid);os.setresuid(account.pw_uid,account.pw_uid,account.pw_uid)
  os.sched_setaffinity(0,set(sorted(os.sched_getaffinity(0))[:2]))
  if os.getuid()==0 or os.getgroups():raise RuntimeError('unprivileged identity required')
 cmd=[str(BWRAP),'--unshare-user','--unshare-net','--unshare-pid','--unshare-ipc','--unshare-uts','--cap-drop','ALL','--die-with-parent','--tmpfs','/']
 for d in ['/usr','/bin','/sbin','/lib','/lib64']:
  p=Path(d)
  if p.is_symlink():cmd+=['--symlink',os.readlink(p),d]
  elif p.is_dir():cmd+=['--ro-bind',d,d]
 cmd+=['--dir','/etc','--ro-bind',str(PACKET/'hosts'),'/etc/hosts','--ro-bind',str(PACKET/'nsswitch.conf'),'/etc/nsswitch.conf']
 for f in ['/etc/ld.so.cache','/etc/os-release','/etc/passwd','/etc/group']:
  if Path(f).is_file():cmd+=['--ro-bind',f,f]
 cmd+=['--proc','/proc','--dev','/dev','--tmpfs','/tmp','--dir','/sys','--ro-bind',str(GO),'/go','--ro-bind',str(MODS),'/gomodcache','--ro-bind',str(source),'/source','--ro-bind',str(PACKET/'inner.py'),'/inner.py','--bind',str(work),'/work','--bind',str(CACHE),'/gocache','--chdir','/source/nexus','--clearenv']
 env={'PATH':'/go/bin:/usr/bin:/bin','HOME':'/work/home','TMPDIR':'/work/tmp','GOCACHE':'/gocache','GOMODCACHE':'/gomodcache','GOTOOLCHAIN':'local','GOWORK':'/source/go.work','GOPROXY':'off','GOSUMDB':'off','GOMAXPROCS':'2','GOFLAGS':'-p=2','CGO_ENABLED':'1','LC_ALL':'C','PYTHONDONTWRITEBYTECODE':'1','SESSION25_PARENT_NS':json.dumps({n:os.readlink('/proc/self/ns/'+n) for n in ['net','pid','user','mnt','ipc','uts']})}
 for k,v in env.items():cmd+=['--setenv',k,v]
 cmd+=['/usr/bin/python3','/inner.py',*argv]
 before=manifest(source);start=time.monotonic()
 print(json.dumps({'label':label,'state':'started','source_files':len(before),'command':argv}),flush=True)
 p=subprocess.Popen(cmd,cwd='/tmp',stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.PIPE,preexec_fn=drop,start_new_session=True,env={'PATH':'/usr/bin:/bin'})
 timed_out=False
 try:out,err=p.communicate(timeout=timeout)
 except subprocess.TimeoutExpired:
  timed_out=True;os.killpg(p.pid,signal.SIGKILL);out,err=p.communicate(timeout=5)
 (ROOT/(label+'.stdout')).write_bytes(out);(ROOT/(label+'.stderr')).write_bytes(err)
 checks=json.loads((work/'isolation.json').read_text()) if (work/'isolation.json').exists() else {}
 events=[]
 for l in out.splitlines():
  try:v=json.loads(l)
  except (ValueError,TypeError):continue
  if isinstance(v,dict) and v.get('Action') in ['pass','fail','skip'] and v.get('Test'):events.append({k:v.get(k) for k in ['Test','Action','Elapsed']})
 after=manifest(source)
 result={'label':label,'argv':argv,'head':platform.node(),'utc':__import__('datetime').datetime.now(__import__('datetime').timezone.utc).isoformat(), 'bwrap_sha256':sha(BWRAP),'exit_code':p.returncode,'seconds':time.monotonic()-start,'timeout':timed_out,'isolation':checks,'source_initial':before,'source_final':after,'source_unchanged':before==after,'stdout_sha256':sha(ROOT/(label+'.stdout')),'stderr_sha256':sha(ROOT/(label+'.stderr')),'events':events,'direct_child_reaped':p.poll() is not None}
 # Namespace PID 1 and --die-with-parent dispose all descendants when the test exits.
 try:os.killpg(p.pid,0);result['outer_group_gone']=False
 except ProcessLookupError:result['outer_group_gone']=True
 shutil.rmtree(work);result['temporary_state_removed']=not work.exists()
 dump(ROOT/(label+'.json'),result)
 print(json.dumps({k:v for k,v in result.items() if k not in ['source_initial','source_final','isolation','events']},sort_keys=True),flush=True)
 if err:print(err.decode(errors='replace')[-5000:],flush=True)
 if p.returncode:print(out.decode(errors='replace')[-10000:],flush=True)
 return result

def main():
 if platform.node()!='vps-5a8c6940' or os.geteuid()!=0:raise RuntimeError('head required; no worker fallback')
 if sha(BWRAP)!=EXPECTED_BWRAP:raise RuntimeError('bwrap hash mismatch')
 mode=sys.argv[1]
 if mode=='prepare':
  # Preserve the failed setup receipt before sealing corrected inputs.
  for label in ['red-system','green-unit','green-system']:
   for suffix in ['json','stdout','stderr']:
    old=ROOT/(label+'.'+suffix)
    if old.exists() and not (ROOT/(label+'-candidate01.'+suffix)).exists():shutil.copyfile(old,ROOT/(label+'-packet01.'+suffix))
  expected=json.loads((ROOT/'baseline-manifest.json').read_text())
  for item in expected:
   if item['path']!='nexus/cmd/server/auth_session_system_test.go' and sha(ROOT/'baseline'/item['path'])!=item['sha256']:raise RuntimeError('baseline hash mismatch '+item['path'])
  files=list((ROOT/'overlay/nexus/cmd/server').glob('*session*.go'))
  subprocess.run([str(GO/'bin/gofmt'),'-w',*[str(x) for x in files]],check=True,timeout=20)
  if PACKET.exists():raise RuntimeError('sealed packet already exists')
  PACKET.mkdir(mode=0o755)
  red=PACKET/'baseline';green=PACKET/'green'
  shutil.copytree(ROOT/'baseline',red)
  shutil.copyfile(ROOT/'overlay/nexus/cmd/server/auth_session_system_test.go',red/'nexus/cmd/server/auth_session_system_test.go')
  shutil.copytree(red,green)
  shutil.copytree(ROOT/'overlay',green,dirs_exist_ok=True)
  shutil.copyfile(ROOT/'inner.py',PACKET/'inner.py')
  (PACKET/'hosts').write_text('127.0.0.1 localhost\n::1 localhost\n');(PACKET/'nsswitch.conf').write_text('hosts: files\n')
  for x in PACKET.rglob('*'):x.chmod(0o555 if x.is_dir() else 0o444)
  for p in [MODS,CACHE]:
   p.mkdir(exist_ok=True);os.chown(p,65534,65534);p.chmod(0o700)
  # Dependency acquisition only: never starts a product executable or accesses product state.
  env={'PATH':str(GO/'bin')+':/usr/bin:/bin','HOME':str(MODS),'GOMODCACHE':str(MODS),'GOCACHE':str(CACHE),'GOTOOLCHAIN':'local','GOWORK':str(green/'go.work'),'GOMAXPROCS':'2','GOFLAGS':'-p=2','GOPROXY':'https://goproxy.io','GOSUMDB':'sum.golang.org'}
  def drop():
   os.setgroups([]);os.setresgid(65534,65534,65534);os.setresuid(65534,65534,65534);os.sched_setaffinity(0,set(sorted(os.sched_getaffinity(0))[:2]))
  start=time.monotonic();p=subprocess.run([str(GO/'bin/go'),'mod','download'],cwd=green/'nexus',env=env,preexec_fn=drop,capture_output=True,timeout=240)
  (ROOT/'dependency-prepare.stdout').write_bytes(p.stdout);(ROOT/'dependency-prepare.stderr').write_bytes(p.stderr)
  receipt={'exit_code':p.returncode,'seconds':time.monotonic()-start,'uid':65534,'cpu_limit':2,'product_processes_started':False,'stderr':p.stderr.decode(errors='replace')[-5000:]}
  dump(ROOT/'dependency-prepare.json',receipt)
  print(json.dumps({'preparation':receipt,'formatted_files':{str(x.relative_to(ROOT/'overlay')):sha(x) for x in files}}),flush=True)
  raise SystemExit(p.returncode)
 red=PACKET/'baseline';green=PACKET/'green'
 if not red.is_dir() or not green.is_dir():raise RuntimeError('prepare inputs first')
 selected='^(TestRealProcess_GuestSessionExecDenied|TestRealProcess_GuestSessionExecAllowWhoami|TestRealProcess_MemberSessionMatrix|TestRealProcess_Session25TLSLifecycle)$'
 if mode=='red':r=run('red-system',red,['go','test','-json','-tags=system','-count=1','-p=2','-parallel=2','-timeout=420s','-run',selected,'./cmd/server'],480)
 elif mode=='green':r=run('green-system',green,['go','test','-json','-tags=system','-count=1','-p=2','-parallel=2','-timeout=420s','-run',selected,'./cmd/server'],480)
 elif mode=='unit':r=run('green-unit',green,['go','test','-json','-race','-short','-count=1','-p=2','-parallel=2','-timeout=420s','./cmd/server','./cmd/server/middleware','./internal/auth'],480)
 elif mode=='vet':r=run('green-vet',green,['go','vet','-p=2','./cmd/server','./cmd/server/middleware','./internal/auth'],420)
 else:raise RuntimeError('unknown mode')
 raise SystemExit(r['exit_code'])

if __name__=='__main__':main()
