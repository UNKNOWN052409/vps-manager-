import os,sys,json,time,hashlib,pwd,platform,subprocess,signal,tempfile,shutil
from pathlib import Path
ROOT=Path(__file__).resolve().parent
GO=Path('/tmp/fabric-audit-tools/go')
BWRAP=Path('/usr/bin/bwrap')
def sha(p):return hashlib.sha256(Path(p).read_bytes()).hexdigest()
def manifest(p):return {str(x.relative_to(p)).replace(os.sep,'/'):sha(x) for x in sorted(p.rglob('*')) if x.is_file()}
def main():
 if platform.node()!='vps-5a8c6940' or os.geteuid()!=0:raise RuntimeError('head required; no worker fallback')
 if sha(BWRAP)!='523da3e7399044be5163aee6f57a77a6bef7454376e28f0a0627920bae1b76b6':raise RuntimeError('bwrap mismatch')
 packet=Path(tempfile.mkdtemp(prefix='metrics43-frozen-',dir='/tmp'));packet.chmod(0o755)
 shutil.copytree(ROOT/'source',packet/'source');shutil.copyfile(ROOT/'inner.py',packet/'inner.py')
 for x in packet.rglob('*'):x.chmod(0o555 if x.is_dir() else 0o444)
 source=packet/'source';before=manifest(source)
 if before!=json.loads((ROOT/'source-manifest.json').read_text()):raise RuntimeError('source mismatch')
 work=Path(tempfile.mkdtemp(prefix='metrics43-',dir='/tmp'));account=pwd.getpwnam('nobody')
 for name in ['home','cache','tmp']:(work/name).mkdir()
 for p in [work,*work.iterdir()]:os.chown(p,account.pw_uid,account.pw_gid);p.chmod(0o700)
 def drop():
  os.umask(0o077);os.setgroups([]);os.setresgid(account.pw_gid,account.pw_gid,account.pw_gid);os.setresuid(account.pw_uid,account.pw_uid,account.pw_uid);os.sched_setaffinity(0,set(sorted(os.sched_getaffinity(0))[:2]))
 cmd=[str(BWRAP),'--unshare-user','--unshare-net','--unshare-pid','--unshare-ipc','--unshare-uts','--cap-drop','ALL','--die-with-parent','--tmpfs','/']
 for d in ['/usr','/bin','/sbin','/lib','/lib64']:
  p=Path(d)
  if p.is_symlink():cmd+=['--symlink',os.readlink(p),d]
  elif p.is_dir():cmd+=['--ro-bind',d,d]
 cmd+=['--dir','/etc']
 for f in ['/etc/ld.so.cache','/etc/os-release','/etc/passwd','/etc/group']:
  if Path(f).is_file():cmd+=['--ro-bind',f,f]
 cmd+=['--proc','/proc','--dev','/dev','--tmpfs','/tmp','--dir','/sys','--ro-bind',str(GO),'/go','--ro-bind',str(source),'/source','--ro-bind',str(packet/'inner.py'),'/inner.py','--bind',str(work),'/work','--chdir','/source','--clearenv']
 env={'PATH':'/go/bin:/usr/bin:/bin','HOME':'/work/home','TMPDIR':'/work/tmp','GOCACHE':'/work/cache','GOMODCACHE':'/work/home/mod','GOTOOLCHAIN':'local','GOWORK':'off','GOPROXY':'off','GOSUMDB':'off','GOMAXPROCS':'2','GOFLAGS':'-p=2','CGO_ENABLED':'0','LC_ALL':'C','PYTHONDONTWRITEBYTECODE':'1','METRICS43_PARENT_NS':json.dumps({n:os.readlink('/proc/self/ns/'+n) for n in ['net','pid','user','mnt','ipc','uts']})}
 for k,v in env.items():cmd+=['--setenv',k,v]
 argv=['go','test','-json','-count=1','-p=2','-parallel=2','-mod=readonly','-timeout=60s','./...'];cmd+=['/usr/bin/python3','/inner.py',*argv]
 start=time.monotonic();p=subprocess.Popen(cmd,cwd='/tmp',stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.PIPE,preexec_fn=drop,start_new_session=True,env={'PATH':'/usr/bin:/bin'})
 timed_out=False
 try:out,err=p.communicate(timeout=120)
 except subprocess.TimeoutExpired:timed_out=True;os.killpg(p.pid,signal.SIGKILL);out,err=p.communicate(timeout=5)
 (ROOT/'probe02.stdout').write_bytes(out);(ROOT/'probe02.stderr').write_bytes(err)
 checks=json.loads((work/'isolation.json').read_text()) if (work/'isolation.json').exists() else {}
 result={'schema':1,'task':'R43-METRICS-INDEPENDENT','probe_kind':'registry-only semantic observations, not package or deployed-telemetry acceptance','head':platform.node(),'argv':argv,'cpu_limit':2,'concurrent_jobs':1,'go_version':subprocess.check_output([str(GO/'bin/go'),'version'],text=True).strip(),'bwrap_sha256':sha(BWRAP),'isolation':checks,'source_before':before,'source_after':manifest(source),'exit_code':p.returncode,'timed_out':timed_out,'seconds':time.monotonic()-start,'stdout_sha256':sha(ROOT/'probe02.stdout'),'stderr_sha256':sha(ROOT/'probe02.stderr'),'direct_child_reaped':p.poll() is not None}
 try:os.killpg(p.pid,0);result['outer_group_gone']=False
 except ProcessLookupError:result['outer_group_gone']=True
 shutil.rmtree(work)
 for x in packet.rglob('*'):
  if x.is_dir():x.chmod(0o755)
 shutil.rmtree(packet);result['temporary_state_removed']=not work.exists() and not packet.exists()
 (ROOT/'probe02.json').write_text(json.dumps(result,sort_keys=True,indent=2)+'\n')
 payload={name:__import__('base64').b64encode((ROOT/name).read_bytes()).decode() for name in ['probe02.json','probe02.stdout','probe02.stderr']}
 print('METRICS43_RESULT_Z='+__import__('base64').b64encode(__import__('zlib').compress(json.dumps(payload).encode(),9)).decode(),flush=True)
 raise SystemExit(p.returncode)
if __name__=='__main__':main()
