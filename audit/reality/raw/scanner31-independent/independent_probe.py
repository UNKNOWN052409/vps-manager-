import base64,contextlib,hashlib,io,json,os,pathlib,platform,re,shutil,signal,subprocess,sys,tempfile,time,traceback,unittest,zlib

def sha(data):return hashlib.sha256(data).hexdigest()
report={'schema':1,'task':'R31-INDEPENDENT','started_unix':time.time(),'node':platform.node(),'pid':os.getpid(),'suites':[],'processes':[],'probes':[],'format':[]}
try:
 allowed=sorted(os.sched_getaffinity(0));os.sched_setaffinity(0,allowed[:2]);report['affinity']=sorted(os.sched_getaffinity(0))
 os.environ.update({'GOMAXPROCS':'2','GOFLAGS':'-p=2','GOWORK':'off','PYTHONDONTWRITEBYTECODE':'1'})
 for key in ('SCANNER_BINARY','SCANNER_VARIANT','SCANNER_PREIMAGE'):os.environ.pop(key,None)
 go=pathlib.Path.home()/'.cache/codex-go-1.26.3/go/bin/go'
 if not go.is_file():
  located=shutil.which('go')
  if not located:raise RuntimeError('Go compiler missing; no skips permitted')
  go=pathlib.Path(located)
 os.environ['PATH']=str(go.parent)+os.pathsep+os.environ['PATH']
 report['go']=subprocess.run([str(go),'version'],capture_output=True,text=True,timeout=20,check=True).stdout.strip()
 packet=pathlib.Path('source-inputs.json.z').read_bytes();report['input_packet_sha256']=sha(packet)
 files=json.loads(zlib.decompress(packet))
 original_run=subprocess.run;original_popen=subprocess.Popen;original_tmp=tempfile.TemporaryDirectory
 owned=[];calls=[];dirs=[];built={}
 class Popen(original_popen):
  def __init__(self,*args,**kwargs):
   super().__init__(*args,**kwargs);owned.append(self.pid)
 def run(argv,*args,**kwargs):
  kwargs.setdefault('start_new_session',True)
  start=time.monotonic()
  try:
   result=original_run(argv,*args,**kwargs)
  except subprocess.CalledProcessError as error:
   calls.append({'argv':list(map(str,argv)),'exit_code':error.returncode,'stdout':error.stdout,'stderr':error.stderr,'seconds':time.monotonic()-start});raise
  row={'argv':list(map(str,argv)),'exit_code':result.returncode,'stdout':result.stdout,'stderr':result.stderr,'seconds':time.monotonic()-start}
  if len(argv)>3 and str(argv[1])=='build' and result.returncode==0:
   binary=pathlib.Path(argv[argv.index('-o')+1]);source=pathlib.Path(argv[-1]);kind='original' if 'preimage' in source.parts else 'current';keep=root/'binaries'/kind/source.stem;keep.parent.mkdir(parents=True,exist_ok=True);shutil.copy2(binary,keep);built[(kind,source.stem)]=keep;row['binary_sha256']=sha(binary.read_bytes());row['source_sha256']=sha(source.read_bytes())
  calls.append(row);return result
 class TemporaryDirectory(original_tmp):
  def __init__(self,*args,**kwargs):
   super().__init__(*args,**kwargs);dirs.append(self.name)
 with original_tmp(prefix='scanner31-independent-') as outer:
  root=pathlib.Path(outer);root.chmod(0o755);report['temporary_root']=outer
  for relative,encoded in files.items():
   target=root/relative;target.parent.mkdir(parents=True,exist_ok=True);target.write_bytes(base64.b64decode(encoded,validate=True))
  report['source_before']={relative:sha((root/relative).read_bytes()) for relative in files}
  subprocess.Popen=Popen;subprocess.run=run;tempfile.TemporaryDirectory=TemporaryDirectory
  for kind in ('current','original'):
   if kind=='original':os.environ['SCANNER_PREIMAGE']='1'
   else:os.environ.pop('SCANNER_PREIMAGE',None)
   out=io.StringIO();call_start=len(calls);dir_start=len(dirs)
   loader=unittest.TestLoader();suite=loader.discover(str(root/'scripts/reality'),pattern='test_audit_scanners.py');identities=[]
   def walk(s):
    for item in s:
     if isinstance(item,unittest.TestSuite):walk(item)
     else:identities.append(item.id())
   walk(suite)
   result=unittest.TextTestRunner(stream=out,verbosity=2).run(suite)
   report['suites'].append({'kind':kind,'discovery_pattern':'test_audit_scanners.py','roots':identities,'tests_run':result.testsRun,'failures':len(result.failures),'errors':len(result.errors),'skips':len(result.skipped),'successful':result.wasSuccessful(),'output':out.getvalue(),'calls':calls[call_start:],'temporary_directories':[{'path':p,'exists_after_suite':os.path.exists(p)} for p in dirs[dir_start:]]})
  os.environ.pop('SCANNER_PREIMAGE',None)
  fixtures=root/'probes';fixtures.mkdir()
  lineage=fixtures/'lineage';lineage.mkdir();selected=lineage/'requested';selected.mkdir()
  (selected/'target.go').write_text('package sample\nvar Requested = func() {}\ntype bridgeRequested struct{}\n')
  (lineage/'target.go').write_text('package sample\nvar CwdDecoy = func() {}\ntype bridgeCwdDecoy struct{}\n')
  for kind in ('current','original'):
   for variant in ('scanner','scanner_v2','scanner_v3'):
    b=built[(kind,variant)];r=run([str(b),str(selected)],cwd=lineage,capture_output=True,text=True,timeout=20)
    report['probes'].append({'kind':kind,'variant':variant,'case':'positive_lineage_and_finding_filename','exit_code':r.returncode,'stdout':r.stdout,'stderr':r.stderr})
  denied=fixtures/'denied';denied.mkdir();(denied/'ok.go').write_text('package sample\n');(denied/'unreadable.go').write_text('package sample\n');(denied/'unreadable.go').chmod(0)
  (denied/'closed').mkdir();(denied/'closed'/'hidden.go').write_text('package sample\n');(denied/'closed').chmod(0)
  def demote():
   os.setgroups([]);os.setgid(65534);os.setuid(65534)
  for variant in ('scanner','scanner_v2','scanner_v3'):
   b=built[('current',variant)];r=run([str(b),str(denied)],cwd=root,capture_output=True,text=True,timeout=20,**({'preexec_fn':demote} if os.geteuid()==0 else {}))
   report['probes'].append({'kind':'current','variant':variant,'case':'permission_read_and_traversal_error','exit_code':r.returncode,'stdout':r.stdout,'stderr':r.stderr,'child_uid':65534 if os.geteuid()==0 else os.geteuid()})
  (denied/'unreadable.go').chmod(0o644);(denied/'closed').chmod(0o755)
  links=fixtures/'directory-symlink';links.mkdir();(links/'linked').symlink_to(selected,target_is_directory=True)
  for variant in ('scanner','scanner_v2','scanner_v3'):
   b=built[('current',variant)];r=run([str(b),str(links)],cwd=root,capture_output=True,text=True,timeout=20)
   report['probes'].append({'kind':'current','variant':variant,'case':'directory_symlink_scope','exit_code':r.returncode,'stdout':r.stdout,'stderr':r.stderr})
  for variant in ('scanner','scanner_v2','scanner_v3'):
   source=root/'vault/audit'/(variant+'.go');r=run([str(go.parent/'gofmt'),str(source)],capture_output=True,text=True,timeout=20)
   d=run([str(go.parent/'gofmt'),'-d',str(source)],capture_output=True,text=True,timeout=20)
   report['format'].append({'path':'vault/audit/'+variant+'.go','exit_code':r.returncode,'input_sha256':sha(source.read_bytes()),'formatted_sha256':sha(r.stdout.encode()),'changed':r.stdout.encode()!=source.read_bytes(),'diff':d.stdout})
  report['source_after']={relative:sha((root/relative).read_bytes()) for relative in files}
  subprocess.Popen=original_popen;subprocess.run=original_run;tempfile.TemporaryDirectory=original_tmp
  for pid in owned:
   try:os.killpg(pid,0);gone=False
   except ProcessLookupError:gone=True
   if not gone:
    os.killpg(pid,signal.SIGKILL)
   report['processes'].append({'pid':pid,'group_gone_before_extra_cleanup':gone})
 report['temporary_root_absent']=not pathlib.Path(outer).exists()
 report['finished_unix']=time.time()
 report['observer_completed']=True
except BaseException:
 report['observer_completed']=False;report['observer_error']=traceback.format_exc();report['finished_unix']=time.time()
finally:
 print('R31_RESULT_Z '+base64.b64encode(zlib.compress(json.dumps(report,separators=(',',':')).encode())).decode(),flush=True)
raise SystemExit(0 if report.get('observer_completed') else 2)
