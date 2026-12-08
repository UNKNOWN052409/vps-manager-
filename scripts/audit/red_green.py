"""Replay focused regression properties against exact saved pre-fix bytes."""
import argparse,base64,hashlib,json,os,re,shutil,subprocess,tempfile,zlib
from pathlib import Path
from cluster_bootstrap import ensure_go
ROOT=Path(__file__).resolve().parents[2]
CASES={
 'executor_stop':dict(module='sentry',package='./internal/executor',fixture='pre-executor-metadata.json',source='internal/executor/process_runtime.go',tests=['TestProcessRuntimeStopAllowsConcurrentMetadataProperty']),
 'workload_pragma':dict(module='nexus',package='./internal/workload',fixture='pre-workload-pragmas.json',source='internal/workload/manager.go',tests=['TestWorkloadSQLiteConnectionPragmasProperty']),
 'admission':dict(module='nexus',package='./internal/lb',fixture='pre-atomic-admission.json',source='internal/lb/balancer.go',tests=['TestAdmissionConcurrentCompletionReleasesOnce']),
 'terminal':dict(module='sentry',package='./internal/terminal',fixture='pre-terminal-ownership.json',source='internal/terminal/manager.go',tests=['TestSessionWriteOwnsOutputProperty','TestAttachOwnsInputProperty']),
 'terminal_reader':dict(module='sentry',package='./internal/terminal',fixture='pre-terminal-reader.json',source='internal/terminal/manager.go',tests=['TestSessionReadPartitionProperty','TestAttachInputFinalBytesBeforeErrorProperty']),
 'deployment':dict(module='nexus',package='./internal/deploy',fixture='pre-deployment-snapshot.json',source='internal/deploy/engine.go',tests=['TestDeploymentSnapshotOwnershipProperty']),
 'executor_meta':dict(module='sentry',package='./internal/executor',fixture='pre-executor-metadata.json',source='internal/executor/process_runtime.go',tests=['TestProcessRuntimeMetadataSnapshotsDoNotAlias']),
 'executor_process':dict(module='sentry',package='./internal/executor',fixture='pre-executor-process.json',source='internal/executor/manager.go',tests=['TestManagerProcessSnapshotsDoNotAlias']),
}
def main():
 parser=argparse.ArgumentParser();parser.add_argument('--case',choices=CASES,default='admission');args=parser.parse_args();case=CASES[args.case]
 go=ensure_go();fixture=json.loads((ROOT/'audit/fixtures'/case['fixture']).read_text());old=zlib.decompress(base64.b64decode(fixture['data']));expected=fixture.get('source_sha256',fixture.get('sha256'))
 if hashlib.sha256(old).hexdigest()!=expected:raise ValueError('pre-fix fixture hash mismatch')
 rows={}
 with tempfile.TemporaryDirectory(prefix=args.case+'-regression-') as temp:
  target=Path(temp)
  for module in [case['module'],'protocol']:shutil.copytree(ROOT/module,target/module)
  (target/'go.work').write_text('go 1.26.3\nuse (\n./'+case['module']+'\n./protocol\n)\n')
  command=[go,'test','-count=1','-run','^('+'|'.join(case['tests'])+')$',case['package']]
  for state in ['fixed','pre_fix']:
   if state=='pre_fix':(target/case['module']/case['source']).write_bytes(old)
   p=subprocess.run(command,cwd=target/case['module'],env=dict(os.environ,GOWORK=str(target/'go.work')),text=True,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,timeout=120)
   rows[state]=dict(exit_code=p.returncode,output=p.stdout[-6000:],output_sha256=hashlib.sha256(p.stdout.encode()).hexdigest(),observed_test_failures=re.findall(r'(?m)^--- FAIL: ([^ (]+)',p.stdout),compile_failure='build failed' in p.stdout)
 valid=rows['fixed']['exit_code']==0 and rows['pre_fix']['exit_code']!=0 and all(name in rows['pre_fix']['observed_test_failures'] for name in case['tests']) and not rows['pre_fix']['compile_failure']
 report=dict(case=args.case,regression_sensitive=valid,pre_fix_source_sha256=expected,command=command,results=rows)
 print('AUDIT_RED_GREEN_JSON '+json.dumps(report,separators=(',',':')),flush=True);return int(not valid)
if __name__=='__main__':raise SystemExit(main())
