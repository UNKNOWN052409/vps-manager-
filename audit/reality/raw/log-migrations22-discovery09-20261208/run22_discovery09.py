#!/usr/bin/env python3
import base64, hashlib, json, pathlib, platform, re, zlib
from packet_worker import run_packet, canonical_job_sha256
stage = pathlib.Path(__file__).resolve().parent
sha = lambda b: hashlib.sha256(b).hexdigest()
plan_bytes = (stage / 'plan.json').read_bytes()
plan = json.loads(plan_bytes)
assert sha((stage / 'packet_worker.py').read_bytes()) == plan['packet_worker_sha256']
blob = (stage / 'source-packet.json.z').read_bytes()
assert sha(blob) == plan['packet_sha256']
source = json.loads(zlib.decompress(blob))
receipts = {}
for condition, member in [('red', 'before'), ('green', 'after')]:
    files = {p:base64.b64decode(b, validate=True) for p,b in dict(source['common'], **source[member]).items()}
    source_map = {p:sha(b) for p,b in files.items()}
    assert len(files) == plan['member_count']
    expected = plan['before_property_sha256'] if condition == 'red' else plan['after_property_sha256']
    assert source_map[plan['only_source_difference']] == expected
    assert all(source_map[p] == h for p,h in plan['common_map'].items())
    spec = {'argv':plan['command'], 'cwd':'.', 'timeout_seconds':360,
            'expected_exit':1 if condition=='red' else 0, 'min_tests':10,
            'required_output':(["No such file or directory: 'None'", 'test_internal_import_is_inert.*ERROR'] if condition=='red'
                               else ['R22_DISCOVERY_EVIDENCE ', 'test_server_fatalf_compiles_and_exits_without_running_defers.*ok']),
            'forbidden_output':['SyntaxError:', 'ModuleNotFoundError:']}
    job = {'schema':1, 'id':'LOG-MIGRATIONS22-DISCOVERY09-'+condition.upper(), 'go':True, 'node':True,
           'scope':plan['scope'], 'cohort_id':plan['id'], 'attempt_id':condition+'-attempt01',
           'source_map_sha256':sha(json.dumps(source_map,sort_keys=True,separators=(',',':')).encode()),
           'files':{p:base64.b64encode(b).decode() for p,b in files.items()}, 'commands':[spec]}
    job['job_sha256'] = canonical_job_sha256(job)
    (stage / (condition+'-job.json')).write_text(json.dumps({k:v for k,v in job.items() if k!='files'},indent=2)+'\n')
    receipt = run_packet(job, emit=False)
    receipt['input_source_map'] = source_map
    receipt['source_map_unchanged'] = ({r['path']:r['sha256'] for r in receipt['source']} == source_map ==
                                      {r['path']:r['sha256'] for r in receipt.get('final_source',[])})
    receipt['plan_sha256'] = sha(plan_bytes)
    receipt['driver_sha256'] = sha(pathlib.Path(__file__).read_bytes())
    packed = zlib.compress(json.dumps(receipt,separators=(',',':')).encode())
    (stage / (condition+'-receipt.json.z')).write_bytes(packed)
    receipts[condition] = {'sha256':sha(packed), 'data':base64.b64encode(packed).decode()}
    print('R22_DISCOVERY_PROGRESS '+json.dumps({'condition':condition, 'all_expected':receipt['all_expected'],
          'source_map_unchanged':receipt['source_map_unchanged'], 'setup_error':receipt.get('setup_error'),
          'commands':[{k:c.get(k) for k in ('exit_code','seconds','test_counts','timed_out','output_limit_exceeded')}
                      for c in receipt['commands']]}),flush=True)
result = {'schema':1,'node':platform.node(),'cohort_id':plan['id'], 'plan_sha256':sha(plan_bytes),
          'packet_sha256':sha(blob), 'driver_sha256':sha(pathlib.Path(__file__).read_bytes()),'receipts':receipts}
packed = zlib.compress(json.dumps(result,separators=(',',':')).encode())
(stage / 'result.json.z').write_bytes(packed)
print('R22_DISCOVERY_RESULT_Z '+base64.b64encode(packed).decode(),flush=True)
raise SystemExit(0 if all(json.loads(zlib.decompress(base64.b64decode(v['data'])))['all_expected'] for v in receipts.values()) else 2)
