import base64,hashlib,json,os,pathlib,zlib
from packet_worker import run_packet,canonical_job_sha256
stage=pathlib.Path(__file__).resolve().parent
os.chdir(stage)
sha=lambda b:hashlib.sha256(b).hexdigest()
plan=json.loads((stage/'compatibility-plan.json').read_text())
original=json.loads((stage/'plan.json').read_text())
blob=(stage/'source-packet.json.z').read_bytes()
assert sha(blob)==plan['source_packet_sha256']
source=json.loads(zlib.decompress(blob))
files={p:base64.b64decode(b,validate=True) for p,b in source['files'].items()}
assert {p:sha(b) for p,b in files.items()}==source['sha256']
for p,filename,digest in [('sentry/cmd/agent/main.go','heartbeat-main-after.go',plan['candidate_main_sha256']),
                        ('sentry/cmd/agent/initial_heartbeat_cancel_property_test.go','initial_heartbeat_cancel_property_test.formatted.go',plan['formatted_test_sha256']),
                        ('sentry/cmd/agent/heartbeat_telemetry_property_test.go','heartbeat_telemetry_property_test.go',plan['nil_test_sha256'])]:
    data=(stage/filename).read_bytes()
    assert sha(data)==digest
    files[p]=data
os.environ['GOWORK']='off'
os.environ['GOMAXPROCS']='2'
os.environ['GOFLAGS']='-p=2'
expression='^('+'|'.join(plan['required_roots'])+')$'
source_map={p:sha(b) for p,b in files.items()}
job={'schema':1,'id':'HEARTBEAT-CANCEL08-COMPATIBILITY','go':True,
     'scope':plan['reason'],'cohort_id':plan['cohort_id'],'attempt_id':plan['attempt_id'],
     'selected_root_tests':plan['required_roots'],
     'source_map_sha256':sha(json.dumps(source_map,sort_keys=True,separators=(',',':')).encode()),
     'files':{p:base64.b64encode(b).decode() for p,b in files.items()},
     'commands':[{'argv':['go','test','-json','-race','-count=1','-p=2','-parallel=2','-timeout=60s','-run',expression,'./cmd/agent'],
                  'cwd':'sentry','timeout_seconds':180,'expected_exit':0,'min_tests':3,
                  'forbidden_output':['WARNING: DATA RACE','build failed','syntax error','panic:']}]}
job['job_sha256']=canonical_job_sha256(job)
receipt=run_packet(job,emit=False)
receipt['input_source_map']=source_map
receipt['source_map_unchanged']=({r['path']:r['sha256'] for r in receipt['source']}==source_map=={r['path']:r['sha256'] for r in receipt.get('final_source',[])})
receipt['compatibility_plan_sha256']=sha((stage/'compatibility-plan.json').read_bytes())
receipt['driver_sha256']=sha(pathlib.Path(__file__).read_bytes())
packed=zlib.compress(json.dumps(receipt,separators=(',',':')).encode())
(stage/'compatibility-receipt.json.z').write_bytes(packed)
print('CANCEL08_COMPATIBILITY_Z '+base64.b64encode(packed).decode(),flush=True)
raise SystemExit(0 if receipt['all_expected'] and receipt['source_map_unchanged'] else 2)
