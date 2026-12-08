import sys
sys.dont_write_bytecode=True
import datetime,hashlib,json,os,pathlib,platform,resource,unittest
root=pathlib.Path(__file__).resolve().parent
sys.path.insert(0,str(root/'scripts/reality'))
phase=sys.argv[1]
if phase not in ('red','green'):raise SystemExit('unknown phase')
label=sys.argv[2] if len(sys.argv)>2 else phase
if label not in ('red','green','green-attempt02'):raise SystemExit('unknown attempt')
resource.setrlimit(resource.RLIMIT_CPU,(90,90))
resource.setrlimit(resource.RLIMIT_FSIZE,(8*1024*1024,8*1024*1024))
import elastic_ssh,test_elastic_ssh
names=['test_elastic_ssh.EmbeddedPrograms.'+name for name in (
 'test_repair_permission_denied_inspect_retains_indeterminate_and_measures',
 'test_repair_permission_denied_stage_installs_with_indeterminate_marker',
 'test_repair_permission_denied_execute_passes_identity_before_first_write')]
suite=unittest.defaultTestLoader.loadTestsFromNames(names) if phase=='red' else unittest.defaultTestLoader.loadTestsFromModule(test_elastic_ssh)
log=root/(label+'-unittest.log')
started=datetime.datetime.now(datetime.timezone.utc).isoformat()
with log.open('x') as stream: result=unittest.TextTestRunner(stream=stream,verbosity=2).run(suite)
sha=lambda b:hashlib.sha256(b).hexdigest()
receipt={'schema':1,'phase':phase,'label':label,'started_utc':started,'finished_utc':datetime.datetime.now(datetime.timezone.utc).isoformat(),'hostname':platform.node(),'pid':os.getpid(),'python':sys.version,'tests_run':result.testsRun,'failures':len(result.failures),'errors':len(result.errors),'skipped':len(result.skipped),'all_passed':result.wasSuccessful(),'test_failures':[{'test':str(test),'traceback':trace} for test,trace in result.failures+result.errors],'inputs':{str(p.relative_to(root)):sha(p.read_bytes()) for p in sorted((root/'scripts/reality').glob('*.py'))},'log_sha256':sha(log.read_bytes()),'live_pilot':False,'ssh_connections':0}
(root/(label+'-receipt.json')).write_text(json.dumps(receipt,indent=2)+'\n')
print(json.dumps(receipt),flush=True)
print(log.read_text(),end='',flush=True)
raise SystemExit(0 if result.wasSuccessful() else 1)
