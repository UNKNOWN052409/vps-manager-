import fcntl,hashlib,json,os,platform,pwd,shutil,signal,stat,subprocess,sys,tarfile,tempfile,time
from pathlib import Path
ROOT=Path(__file__).resolve().parent;MODE=sys.argv[1];assert MODE=='full';BUNDLE=Path('/root/projects/source09-r26-recovery-20261208-a550ca72/application/application09-20261208-0302e2af-compiled-bundle.tar.gz')
def sha(p):return hashlib.sha256(p.read_bytes()).hexdigest()
def writej(path,obj):
 with path.open('x') as f:json.dump(obj,f,indent=2,sort_keys=True);f.write('\n')
startup=json.loads(Path('/root/projects/source09-certificate34-20261208-be7152e4-verify/result-configured/artifacts/startup-result.json').read_text());assert startup['exit_code']==0 and startup['counts']['PASS']==6 and startup['counts']['FAIL']==0,'REPAIRED_MINIMAL_STARTUP_GATE'
r={'schema':1,'head':platform.node(),'mode':MODE,'started_unix':time.time(),'new_builds':0,'production_edits':False};staging=None;identity=None
lock=(ROOT/'orchestration.lock').open('a');fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
try:
 assert platform.node()=='vps-5a8c6940' and os.geteuid()==0,'AUTHENTICATED_EXPECTED_HEAD_REQUIRED'
 assert sha(BUNDLE)=='37e8e19d004e502fb25d9c5e997567897473e986d87a9a76ad3f22ef58431b0f','FROZEN_BUNDLE_HASH'
 assert sha(Path('/usr/bin/bwrap'))=='523da3e7399044be5163aee6f57a77a6bef7454376e28f0a0627920bae1b76b6','BWRAP_HASH'
 assert sha(ROOT/'format-oracle-09.json')=='2057cb8d5168c5dc61bdb1f5e8590384f14f99e0c5250426ecf46854fe8196cf','ORACLE_HASH'
 hashes=json.loads((ROOT/'format-oracle-09.json').read_text())['final_source_sha256'];assert len(hashes)==766
 staging=Path(tempfile.mkdtemp(prefix=ROOT.name+'-',dir='/tmp'));identity=(staging.stat().st_dev,staging.stat().st_ino)
 with tarfile.open(BUNDLE,'r:gz') as archive:
  members=archive.getmembers();assert len(members)<2500 and sum(m.size for m in members)<256*1024*1024
  for member in members:
   destination=(staging/member.name).resolve();assert destination.is_relative_to(staging) and destination!=staging and (member.isfile() or member.isdir()),'UNSAFE_TAR_MEMBER'
  archive.extractall(staging,filter='data')
 source=staging/'source'
 assert sha(staging/'build-receipt.json')=='91283c66e67010b3bc8fa2ad168acd5f5340c85937d975910aa2175f6efcf13e'
 assert sha(source/'infra-build.json')=='7c1c28809acda04e3d67bcf1a7090560b18852a50e20f7cdc0cc1680392d68bc'
 for rel,h in hashes.items():assert not (source/rel).is_symlink() and sha(source/rel)==h,rel
 binary_hashes={'nexus':'96161ed77c30a357c6f7d515bf53a1a7c961162e0bf9f457162861b97b5c548d','sentry':'23851882881b5b827774bd702f5d4b9bbe3cff5fa92e4b124b2fecf76a3bc4f4'}
 for name,h in binary_hashes.items():assert sha(source/'bin'/name)==h
 r.update(source_count=len(hashes),source_binding_before=True,binary_hashes=binary_hashes,bundle_sha256=sha(BUNDLE))
 for src,dst in [('runner_full.py','runner.py'),('diagnostic_worker.py','diagnostic_worker.py'),('logging-overlay.py','capture_probe.py')]:shutil.copyfile(ROOT/src,staging/dst)
 account=pwd.getpwnam('nobody');assert account.pw_uid>0 and account.pw_gid>0
 for item in sorted(staging.rglob('*'),key=lambda p:len(p.parts),reverse=True):
  assert not item.is_symlink();os.chown(item,account.pw_uid,account.pw_gid);os.chmod(item,0o700 if item.is_dir() else 0o500 if item.parent==source/'bin' else 0o400)
 os.chown(staging,account.pw_uid,account.pw_gid);os.chmod(staging,0o700)
 def drop():
  os.umask(0o077);os.setgroups([]);os.setresgid(account.pw_gid,account.pw_gid,account.pw_gid);os.setresuid(account.pw_uid,account.pw_uid,account.pw_uid)
  if len(os.sched_getaffinity(0))>2:os.sched_setaffinity(0,set(sorted(os.sched_getaffinity(0))[:2]))
  f=dict(line.split(':',1) for line in Path('/proc/self/status').read_text().splitlines() if ':' in line);assert os.getuid()==account.pw_uid and not os.getgroups() and int(f['CapEff'],16)==int(f['CapPrm'],16)==0
 env={'PATH':'/usr/local/bin:/usr/bin:/bin','HOME':str(staging),'TMPDIR':str(staging),'LC_ALL':'C','PYTHONDONTWRITEBYTECODE':'1','GOMAXPROCS':'2'}
 proc=subprocess.Popen([str(Path(sys.executable).resolve()),'-I',str(staging/'runner.py'),MODE],cwd=staging,env=env,stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.PIPE,preexec_fn=drop,start_new_session=True)
 try:stdout,stderr=proc.communicate(timeout=215)
 except subprocess.TimeoutExpired:os.killpg(proc.pid,signal.SIGKILL);stdout,stderr=proc.communicate(timeout=3);r['wrapper_timeout']=True
 for label,data in [('stdout',stdout),('stderr',stderr)]:
  with (ROOT/(MODE+'.driver.'+label+'.log')).open('xb') as f:f.write(data)
 r['probe_exit_code']=proc.returncode
 if (staging/('output-'+MODE)).is_dir():shutil.copytree(staging/('output-'+MODE),ROOT/('result-'+MODE))
 for rel,h in hashes.items():assert sha(source/rel)==h,'SOURCE_MUTATED'
 for name,h in binary_hashes.items():assert sha(source/'bin'/name)==h,'BINARY_MUTATED'
 r.update(source_binding_after=True,binary_binding_after=True,artifacts_exported_before_cleanup=True)
 # Retain the exact previously compiled Sentry bytes for the separately requested provenance check.
 artifact=Path('/root/projects/source09-certificate34-20261208-be7152e4/source09-compiled-sentry')
 if not artifact.exists():
  shutil.copyfile(source/'bin/sentry',artifact);artifact.chmod(0o400)
 assert sha(artifact)==binary_hashes['sentry'];r['retained_sentry']={'path':str(artifact),'sha256':sha(artifact),'bytes':artifact.stat().st_size,'origin_bundle':str(BUNDLE),'member':'source/bin/sentry','new_build':False}
except Exception as e:r.update(error_type=type(e).__name__,error=str(e)[:1500])
finally:
 if staging is not None:
  s=staging.lstat();assert staging.parent==Path('/tmp') and staging.name.startswith(ROOT.name+'-') and not staging.is_symlink() and (s.st_dev,s.st_ino)==identity and shutil.rmtree.avoids_symlink_attacks
  shutil.rmtree(staging);r['temporary_state_removed']=not staging.exists()
 r['finished_unix']=time.time();writej(ROOT/(MODE+'-receipt.json'),r);print(json.dumps(r,sort_keys=True))
sys.exit(1 if r.get('error') else r.get('probe_exit_code',1))
