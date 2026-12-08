#!/usr/bin/env python3
import base64
import hashlib
import json
import pathlib
import platform
import zlib
from packet_worker import run_packet, canonical_job_sha256

stage = pathlib.Path(__file__).resolve().parent
sha = lambda b: hashlib.sha256(b).hexdigest()
plan_bytes = (stage / 'plan-attempt02.json').read_bytes()
plan = json.loads(plan_bytes)
assert sha((stage / 'packet_worker.py').read_bytes()) == plan['packet_worker_sha256']
blob = (stage / 'source-packet-attempt02.json.z').read_bytes()
assert sha(blob) == plan['packet']['sha256']
source = json.loads(zlib.decompress(blob))
receipts = {}
for condition, member in [('red', 'before'), ('green', 'after')]:
    files = {p:base64.b64decode(b, validate=True) for p,b in dict(source['common'], **source[member]).items()}
    expected = plan['preimages'] if condition == 'red' else plan['candidates']
    assert all(sha(files[p]) == digest for p,digest in expected.items())
    assert sha(files[plan['test']['path']]) == plan['test']['sha256']
    source_map = {p:sha(b) for p,b in files.items()}
    argv = ['python3', plan['test']['path'], '--helpers-dir', '.', '--evidence-dir', 'evidence', '--go', 'go']
    if condition == 'red':
        argv.append('--legacy')
    spec = {'argv':argv,'cwd':'.','timeout_seconds':240,'expected_exit':1 if condition=='red' else 0,
            'required_output':['Ran 10 tests', 'R22_EVENT .*test_internal_removes_unused_log_import',
                               'R22_EVENT .*test_server_fatalf_compiles_and_exits_without_running_defers'],
            'forbidden_output':['SyntaxError:', 'ModuleNotFoundError:', 'ERROR: test_']}
    job = {'schema':1,'id':'LOG-MIGRATIONS22-'+condition.upper(),'go':True,
           'scope':'Disposable actual Go compiler/runtime fixtures for R18-D05/D06 only',
           'cohort_id':plan['cohort_id'],'attempt_id':condition+'-attempt02',
           'source_map_sha256':sha(json.dumps(source_map,sort_keys=True,separators=(',',':')).encode()),
           'files':{p:base64.b64encode(b).decode() for p,b in files.items()},'commands':[spec],
           'return_files':['evidence/evidence.json']}
    job['job_sha256'] = canonical_job_sha256(job)
    (stage / (condition+'-attempt02-job.json')).write_text(json.dumps({k:v for k,v in job.items() if k!='files'},indent=2)+'\n')
    receipt = run_packet(job, emit=False)
    receipt['input_source_map'] = source_map
    receipt['source_map_unchanged'] = ({r['path']:r['sha256'] for r in receipt['source']} == source_map ==
                                      {r['path']:r['sha256'] for r in receipt.get('final_source',[])})
    receipt['plan_sha256'] = sha(plan_bytes)
    receipt['driver_sha256'] = sha(pathlib.Path(__file__).read_bytes())
    packed = zlib.compress(json.dumps(receipt,separators=(',',':')).encode())
    (stage / (condition+'-attempt02-receipt.json.z')).write_bytes(packed)
    receipts[condition] = {'sha256':sha(packed),'data':base64.b64encode(packed).decode()}
    print('R22_PROGRESS '+json.dumps({'condition':condition,'all_expected':receipt['all_expected'],
                                     'source_map_unchanged':receipt['source_map_unchanged']}),flush=True)
result = {'schema':1,'node':platform.node(),'cohort_id':plan['cohort_id'],
          'plan_sha256':sha(plan_bytes),'packet_sha256':sha(blob),
          'driver_sha256':sha(pathlib.Path(__file__).read_bytes()),'receipts':receipts}
packed = zlib.compress(json.dumps(result,separators=(',',':')).encode())
(stage / 'result-attempt02.json.z').write_bytes(packed)
print('R22_RESULT_Z '+base64.b64encode(packed).decode(),flush=True)
raise SystemExit(0 if all(json.loads(zlib.decompress(base64.b64decode(v['data'])))['all_expected'] for v in receipts.values()) else 2)
