import base64,contextlib,hashlib,importlib.util,io,json,os,platform,pwd,shutil,sys,tempfile,time,unittest,zlib
from pathlib import Path
payload=json.loads(zlib.decompress(base64.b64decode(sys.argv[1])));index=int(sys.argv[2]);mode=sys.argv[3]
if os.geteuid()==0:
 account=pwd.getpwnam('nobody');assert account.pw_uid>0 and account.pw_gid>0;os.setgroups([]);os.setresgid(account.pw_gid,account.pw_gid,account.pw_gid);os.setresuid(account.pw_uid,account.pw_uid,account.pw_uid)
os.umask(0o077)
status=dict(line.split(':',1) for line in Path('/proc/self/status').read_text().splitlines() if ':' in line);assert os.geteuid()>0 and int(status['CapEff'],16)==int(status['CapPrm'],16)==0
start=time.time();out=io.StringIO();err=io.StringIO();root=Path(tempfile.mkdtemp(prefix='certificate34-test-'));tests=None
try:
 for name,b64 in payload['files'].items():
  assert Path(name).name==name;(root/name).write_bytes(base64.b64decode(b64))
 name='test_infrastructure_certificate34';spec=importlib.util.spec_from_file_location(name,root/(name+'.py'));module=importlib.util.module_from_spec(spec);spec.loader.exec_module(module)
 method=sorted(n for n in dir(module.Certificate34) if n.startswith('test_'))[index];suite=unittest.TestSuite([module.Certificate34(method)])
 if mode=='fixed' and index<12:
  name='test_infrastructure_probe';spec=importlib.util.spec_from_file_location(name,root/(name+'.py'));module2=importlib.util.module_from_spec(spec);spec.loader.exec_module(module2);extra=sorted(n for n in dir(module2.ProbeContracts) if n.startswith('test_'))[index];suite.addTest(module2.ProbeContracts(extra))
 with contextlib.redirect_stdout(out),contextlib.redirect_stderr(err):tests=unittest.TextTestRunner(stream=err,verbosity=2).run(suite)
finally:
 shutil.rmtree(root)
r={'schema':1,'mode':mode,'index':index,'node':platform.node(),'uid':os.getuid(),'gid':os.getgid(),'CapEff':0,'CapPrm':0,'run':tests.testsRun if tests else 0,'failures':len(tests.failures) if tests else None,'errors':len(tests.errors) if tests else None,'skipped':len(tests.skipped) if tests else None,'stdout':out.getvalue(),'stderr':err.getvalue(),'helper_sha256':hashlib.sha256(base64.b64decode(payload['files']['infrastructure_probe.py'])).hexdigest(),'test_sha256':hashlib.sha256(base64.b64decode(payload['files']['test_infrastructure_certificate34.py'])).hexdigest(),'started_unix':start,'finished_unix':time.time(),'temporary_removed':not root.exists(),'exit_code':0 if tests and tests.wasSuccessful() else 1}
print('CERTIFICATE34_RESULT '+json.dumps(r,sort_keys=True));sys.exit(r['exit_code'])
