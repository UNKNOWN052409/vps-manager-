import base64,collections,hashlib,io,json,os,pathlib,platform,re,sys,tarfile,time,zlib
ROOT=pathlib.Path("/root/projects/source09-r26-recovery-20261208-a550ca72")
EXPECTED_HEAD="vps-5a8c6940"
ARCHIVE="0302e2af3eb7bf61b339c97f5449fcffb2f717c853ad60a121e6bc8bc3c64200"
ORACLE="2057cb8d5168c5dc61bdb1f5e8590384f14f99e0c5250426ecf46854fe8196cf"
RUN="application09-20261208-0302e2af"
assert platform.node()==EXPECTED_HEAD and os.geteuid()==0, 'EXPECTED_AUTHENTICATED_HEAD_REQUIRED'
assert ROOT.parent==pathlib.Path('/root/projects') and ROOT.is_dir() and not ROOT.is_symlink()
def readj(p):return json.loads(p.read_bytes())
def sha(b):return hashlib.sha256(b).hexdigest()
def canonical(v):return json.dumps(v,sort_keys=True,separators=(',',':'),allow_nan=False).encode()
def unique(v):return sorted(set(v))
issues=[]
manifest=readj(ROOT/'recovery-manifest.json')
for f in manifest['files']:
 p=ROOT/f['path'];data=p.read_bytes()
 if len(data)!=f['bytes'] or sha(data)!=f['sha256']:issues.append({'kind':'recovery_manifest_mismatch','file':f['path']})
app=ROOT/'application';reg=ROOT/'regressions'
blob=(app/'source09-packet.json.z').read_bytes();ob=(app/'format-oracle-09.json').read_bytes()
assert sha(blob)==ARCHIVE and sha(ob)==ORACLE
assert (reg/'source-packet.json.z').read_bytes()==blob and (reg/'format-oracle-09.json').read_bytes()==ob
packet=json.loads(zlib.decompress(blob));oracle=json.loads(ob);source_hashes=oracle['final_source_sha256']
assert set(packet['files'])==set(packet['sha256'])==set(source_hashes)
for rel,b64 in packet['files'].items():
 if sha(base64.b64decode(b64,validate=True))!=packet['sha256'][rel] or packet['sha256'][rel]!=source_hashes[rel]:issues.append({'kind':'sealed_source_mismatch','path':rel})
jobs=readj(reg/'jobs-unsealed.json');sealed=readj(reg/'jobs.json');jobmap={j['id']:j for j in jobs}
def jhash(j):return sha(canonical({k:v for k,v in j.items() if k not in ('files','cohort_id','attempt_id','job_sha256')}))
assert len(jobs)==len(sealed)==27
for j in sealed:
 if j['id'] not in jobmap or j['job_sha256']!=jhash(jobmap[j['id']]) or {k:v for k,v in j.items() if k!='job_sha256'}!=jobmap[j['id']]:issues.append({'kind':'sealed_job_contract_mismatch','id':j['id']})
receiptfiles=sorted((reg/'receipts').glob('*.json.z'));receipts=[]
for f in receiptfiles:
 data=f.read_bytes();raw=zlib.decompress(data);r=json.loads(raw);entry={'file':f.relative_to(ROOT).as_posix(),'sha256':sha(data),'raw_sha256':sha(raw),'receipt':r};receipts.append(entry)
byid=collections.defaultdict(list)
for x in receipts:byid[x['receipt']['id']].append(x)
collection=readj(reg/'receipts/collection.json')
for target in collection['targets']:
 for entry in target.get('receipts',[]):
  f=reg/'receipts'/entry['file']
  if not f.is_file() or sha(f.read_bytes())!=entry['sha256']:issues.append({'kind':'collection_hash_mismatch','file':str(f)})
rawout=ROOT/'analysis-command-outputs';rawout.mkdir(mode=0o700)
job_results=[];selected_records=[];test_all=collections.Counter();python_totals=collections.Counter();attempts=[]
for job in jobs:
 matches=byid[job['id']]
 if len(matches)!=1:issues.append({'kind':'job_receipt_cardinality','id':job['id'],'receipts':len(matches)})
 for item in matches:
  r=item['receipt'];binding_issues=[]
  for key,expected in [('archive_sha256',ARCHIVE),('cohort_id',job['cohort_id']),('attempt_id',job['attempt_id']),('job_sha256',jhash(job)),('binding_status','bound')]:
   if r.get(key)!=expected:binding_issues.append(key)
  for key in ('source','final_source'):
   rows=r.get(key,[]);h={x['path']:x['sha256'] for x in rows}
   if len(rows)!=766 or h!=source_hashes:binding_issues.append(key)
  if len(r.get('commands',[]))!=len(job['commands']):binding_issues.append('command_count')
  command_results=[]
  for i,(spec,c) in enumerate(zip(job['commands'],r.get('commands',[]))):
   if c.get('argv')!=spec['argv'] or c.get('cwd')!=spec.get('cwd','.'):binding_issues.append('command_'+str(i)+'_argv_or_cwd')
   outputs={}
   for stream in ('stdout','stderr'):
    data=c.get(stream,'').encode();name=job['id']+'-'+str(i)+'.'+stream+'.log';p=rawout/name
    with p.open('xb') as out:out.write(data)
    outputs[stream]={'path':p.relative_to(ROOT).as_posix(),'bytes':len(data),'sha256':sha(data),'scope':'exact UTF-8 re-encoding of retained receipt stream; original byte streams may have used replacement decoding'}
   events=[];parse_errors=[]
   if job.get('go'):
    for lineno,line in enumerate(c.get('stdout','').splitlines(),1):
     if not line.strip():continue
     try:events.append(json.loads(line))
     except Exception as e:parse_errors.append(lineno)
    runs={};terminal={};package_terminal=[]
    for e in events:
     if not isinstance(e,dict):continue
     if not e.get('Test'):
      if e.get('Action') in ('pass','fail','skip'):package_terminal.append({'package':e.get('Package'),'action':e.get('Action')})
      continue
     key=(e.get('Package'),e['Test'])
     if e.get('Action')=='run':runs[key]=runs.get(key,0)+1
     elif e.get('Action') in ('pass','fail','skip'):
      if key in terminal:binding_issues.append('duplicate_terminal_'+e['Test'])
      terminal[key]=e['Action']
    paired={k:v for k,v in terminal.items() if k in runs}
    counts=collections.Counter(paired.values());roots={k:v for k,v in paired.items() if '/' not in k[1]};rootcounts=collections.Counter(roots.values());unpaired=sorted(k[1] for k in runs if k not in terminal)
    selected=[]
    for name in job.get('selected_root_tests',[]):
     hits=[(key,action) for key,action in roots.items() if key[1]==name]
     action=hits[0][1] if len(hits)==1 else 'missing' if not hits else 'ambiguous'
     selected.append({'test':name,'status':action})
     selected_records.append({'job':job['id'],'test':name,'cwd':spec.get('cwd','.'),'package_arg':spec['argv'][-1],'tagged_system':'-tags=system' in spec['argv'],'status':action})
    if parse_errors or unpaired:binding_issues.append('go_event_pairing')
    for k,v in counts.items():test_all[k]+=v
    failed=[{'test':name,'output':''.join(e.get('Output','') for e in events if isinstance(e,dict) and e.get('Action')=='output' and e.get('Test')==name)} for pkg,name in paired if paired[(pkg,name)]=='fail']
    cr={'go_json_rows':len(events),'parse_error_lines':parse_errors,'paired_named_tests':sum(counts.values()),'paired_named_test_counts':dict(counts),'root_test_counts':dict(rootcounts),'unpaired_runs':unpaired,'selected_root_entries':len(selected),'selected_root_statuses':selected,'selected_root_counts':dict(collections.Counter(x['status'] for x in selected)),'unexpected_root_tests':sorted(n for (p,n) in roots if n not in job.get('selected_root_tests',[])),'failed_tests':failed,'package_terminal':package_terminal,'race_warning':any('WARNING: DATA RACE' in c.get(s,'') for s in ('stdout','stderr'))}
   else:
    summary=[]
    for s in ('stdout','stderr'):
     summary.extend(re.finditer(r'(?m)^Ran ([0-9]+) tests? in [^\r\n]+\r?\n(?:[ \t]*\r?\n)*(OK(?: \([^\r\n]*\))?|FAILED(?: \([^\r\n]*\))?)[ \t]*\s*\Z',c.get(s,'')))
    tc=c.get('test_counts',{});ran=tc.get('tests_run',0);skipped=tc.get('skipped',0)
    python_totals.update({'run':ran,'skip':skipped,'executed':ran-skipped})
    tests=re.findall(r'(?m)^(test_\S+) \(([^\r\n]+)\) \.\.\. (ok|FAIL|ERROR|skipped[^\r\n]*)$',c.get('stderr',''))
    cr={'test_counts':tc,'terminal_unittest_summary':c.get('stderr','').strip().splitlines()[-3:],'named_case_events':len(tests),'named_case_statuses':dict(collections.Counter(x[2] for x in tests))}
   cr.update({'index':i,'argv':c.get('argv'),'cwd':c.get('cwd'),'exit_code':c.get('exit_code'),'process_returncode':c.get('process_returncode'),'timed_out':c.get('timed_out'),'output_complete':c.get('output_complete'),'output_limit_exceeded':c.get('output_limit_exceeded'),'process_cleanup':c.get('process_cleanup'),'matches_expectation':c.get('matches_expectation'),'receipt_test_counts':c.get('test_counts'),'raw_outputs':outputs})
   command_results.append(cr)
  jr={'id':job['id'],'receipt_file':item['file'],'receipt_sha256':item['sha256'],'node':r.get('node'),'cohort_id':r.get('cohort_id'),'attempt_id':r.get('attempt_id'),'job_sha256':r.get('job_sha256'),'source_count':len(r.get('source',[])),'final_source_count':len(r.get('final_source',[])),'binding_issues':binding_issues,'all_expected':r.get('all_expected'),'commands':command_results,'scope':job.get('scope')}
  job_results.append(jr)
  if binding_issues:issues.append({'kind':'receipt_binding','id':job['id'],'details':binding_issues})
  attempts.append({'id':job['id'],'cohort_id':r.get('cohort_id'),'attempt_id':r.get('attempt_id'),'receipt':item['file'],'all_expected':r.get('all_expected'),'command_exits':[c.get('exit_code') for c in r.get('commands',[])]})
unique_roots=collections.defaultdict(list)
for x in selected_records:unique_roots[(x['cwd'],x['package_arg'],x['test'])].append(x)
unique_results=[]
for key,rows in sorted(unique_roots.items()):
 statuses=[r['status'] for r in rows]
 status='fail' if 'fail' in statuses else 'pass' if 'pass' in statuses else 'skip' if 'skip' in statuses else 'missing'
 unique_results.append({'cwd':key[0],'package_arg':key[1],'test':key[2],'status':status,'attempt_entries':rows})
app_result=readj(app/(RUN+'-result.json'));build=readj(app/(RUN+'-build-receipt.json'));early=app/(RUN+'-early-build-receipt.json');probe=readj(app/(RUN+'-evidence.json'));focused=readj(app/(RUN+'-focused-evidence.json'));infra=readj(app/(RUN+'-infra-build.json'))
app_issues=[]
for key,expected in [('actual_head',EXPECTED_HEAD),('archive_sha256',ARCHIVE),('format_oracle_sha256',ORACLE)]:
 if app_result.get(key)!=expected:app_issues.append(key)
if build.get('formatted_source_sha256')!=source_hashes or build.get('source_count')!=766:app_issues.append('build_source_oracle')
if sha((app/(RUN+'-build-receipt.json')).read_bytes())!=app_result['build_export']['receipt_sha256']:app_issues.append('build_receipt_hash')
if sha((app/(RUN+'-evidence.json')).read_bytes())!=app_result['probe_evidence_sha256']:app_issues.append('probe_evidence_hash')
if sha((app/(RUN+'-focused-evidence.json')).read_bytes())!=app_result['focused']['evidence_sha256']:app_issues.append('focused_evidence_hash')
if sha((app/(RUN+'-infra-build.json')).read_bytes())!=build['manifest_sha256']:app_issues.append('infra_manifest_hash')
if any(source_hashes.get(p)!=h for p,h in infra['source_files'].items()):app_issues.append('infra_source_oracle')
if build['go_sha256']!=oracle['provenance']['go_binary_sha256'] or build['gofmt_sha256']!=oracle['provenance']['gofmt_binary_sha256']:app_issues.append('go_oracle')
for c in build['commands']:
 for stream in ('stdout','stderr'):
  data=(app/(RUN+'-build-'+c[stream])).read_bytes()
  if sha(data)!=c[stream+'_sha256'] or len(data)!=c[stream+'_bytes']:app_issues.append('build_raw_'+c['label']+'_'+stream)
for s in app_result['steps']:
 for stream in ('stdout','stderr'):
  if stream+'_sha256' not in s:continue
  data=(app/(RUN+'-'+s['label']+'.'+stream)).read_bytes()
  if sha(data)!=s[stream+'_sha256']:app_issues.append('transport_'+s['label']+'_'+stream)
bundle=app/(RUN+'-compiled-bundle.tar.gz')
if sha(bundle.read_bytes())!=app_result['build_export']['bundle_sha256']:app_issues.append('compiled_bundle_hash')
with tarfile.open(bundle,'r:gz') as tar:
 members={m.name:m for m in tar.getmembers()}
 for rel,digest in source_hashes.items():
  m=members.get('source/'+rel)
  if m is None or not m.isfile() or sha(tar.extractfile(m).read())!=digest:app_issues.append('bundle_source_'+rel)
 for name,info in app_result['build_export']['binaries'].items():
  data=tar.extractfile(members['source/bin/'+name]).read()
  if sha(data)!=info['sha256'] or len(data)!=info['bytes']:app_issues.append('bundle_binary_'+name)
 if sha(tar.extractfile(members['build-receipt.json']).read())!=app_result['build_export']['receipt_sha256']:app_issues.append('bundle_receipt')
 if sha(tar.extractfile(members['source/infra-build.json']).read())!=build['manifest_sha256']:app_issues.append('bundle_manifest')
if app_issues:issues.append({'kind':'application_integrity','details':app_issues})
mscstdout=(reg/'msc.stdout').read_text();mscstderr=(reg/'msc.stderr').read_text();sched=[]
for m in re.finditer(r'^--- (job-\d+) on (\S+) \(exit=(-?\d+), attempts=(\d+), resumed_step=(\d+), ([0-9.]+)s\)',mscstdout,re.M):sched.append({'job':m[1],'node':m[2],'exit_code':int(m[3]),'attempts':int(m[4]),'resumed_step':int(m[5]),'seconds':float(m[6])})
distribution=readj(reg/'snapshot-distribution.json');execution=readj(reg/'execution.json')
result={'schema':1,'task':'R26-SOURCE09-VALIDATION','kind':'RECONCILE_RECOVERED_FROZEN_RUNS','analyzed_on':platform.node(),'analyzed_at_unix':time.time(),'source_binding':{'run_id':RUN,'archive_sha256':ARCHIVE,'format_oracle_sha256':ORACLE,'source_count':len(source_hashes),'changed_production_hashes':{k:source_hashes[k] for k in ('nexus/cmd/server/main.go','sentry/cmd/agent/main.go','sentry/cmd/client/main.go')}},'integrity_issues':issues,'recovery':{'files':len(manifest['files']),'bytes':sum(f['bytes'] for f in manifest['files']),'recovery_manifest_sha256':sha((ROOT/'recovery-manifest.json').read_bytes())},'regressions':{'jobs_expected':len(jobs),'receipt_count':len(receipts),'job_receipt_cardinalities':{j['id']:len(byid[j['id']]) for j in jobs},'all_expected_receipts':sum(r['receipt'].get('all_expected') is True for r in receipts),'failing_receipts':sum(r['receipt'].get('all_expected') is not True for r in receipts),'batch_exit_code':execution['batch_exit_code'],'batch_timed_out':execution['batch_timed_out'],'scheduler_observation':mscstderr.strip(),'scheduler_rows':sched,'scheduler_nodes':unique(r['node'] for r in sched),'distinct_execution_hosts':unique(r['receipt'].get('node') for r in receipts),'distribution_registry_targets':distribution['registry_targets'],'distribution_receipt_count':len(distribution['results']),'collection_targets':len(collection['targets']),'collection_transport_failures':[t for t in collection['targets'] if t['status']!='COLLECTED'],'selected_root_entry_denominator':len(selected_records),'selected_root_entry_counts':dict(collections.Counter(r['status'] for r in selected_records)),'unique_root_denominator':len(unique_results),'unique_root_counts':dict(collections.Counter(r['status'] for r in unique_results)),'named_go_tests_and_subtests':{'total':sum(test_all.values()),'counts':dict(test_all)},'python_unittest':dict(python_totals),'job_results':job_results,'unique_roots':unique_results,'all_attempts':attempts},'application':{'status':app_result['status'],'probe_exit_code':app_result['probe_exit_code'],'probe_status':probe['status'],'abort':probe.get('abort'),'checks_denominator':len(probe['checks']),'check_counts':dict(collections.Counter(c['status'] for c in probe['checks'].values())),'check_statuses':{k:v['status'] for k,v in probe['checks'].items()},'focused_exit_code':app_result['focused']['exit_code'],'focused_check_counts':dict(collections.Counter(c['status'] for c in focused['checks'].values())),'compile_exits':{c['label']:c['exit_code'] for c in build['commands']},'build_receipt_sha256':app_result['build_export']['receipt_sha256'],'probe_evidence_sha256':app_result['probe_evidence_sha256'],'manifest_sha256':build['manifest_sha256'],'compiled_bundle_sha256':app_result['build_export']['bundle_sha256'],'binaries':build['binaries'],'unprivileged_identity':app_result['unprivileged_identity'],'isolation_observation':probe['checks']['isolation'],'head_cleanup':app_result['head_temporary_state_removed'],'peer_cleanup':app_result['peer_temporary_state_removed'],'probe_cleanup':probe['temporary_state_removed'],'root_application_launched_in_this_resume':False,'new_validation_runs':0,'integrity_issues':app_issues,'capabilities':probe['capabilities'],'process_evidence':probe['processes'],'raw_process_logs_retained_in_receipt':False},'limits':['Reconciliation of existing frozen executions only; source and harness were not changed.','Scheduler exit 0 is transport completion; three system-tagged command failures remain visible.','Go selected-root entry and distinct-root denominators are separate; absent build-tag roots are not passes.','Hash agreement is evidence binding, not a signature or independent build attestation.','Probe retained per-process digest/markers; original process log was removed with isolated temporary state.']}
with (ROOT/'reconciled-result.json').open('x') as f:json.dump(result,f,indent=2,sort_keys=True);f.write(chr(10))
print(json.dumps({'schema':1,'task':'R26-SOURCE09-VALIDATION','integrity_issues':issues,'regressions':{k:v for k,v in result['regressions'].items() if k not in ('job_results','unique_roots','all_attempts','scheduler_rows','distinct_execution_hosts','job_receipt_cardinalities')},'application':{k:v for k,v in result['application'].items() if k not in ('process_evidence','capabilities','check_statuses','isolation_observation')},'analysis_sha256':sha((ROOT/'reconciled-result.json').read_bytes())},sort_keys=True))
raise SystemExit(0 if not issues else 3)
