import base64, hashlib, json, pathlib, subprocess, sys, zlib
stage=pathlib.Path(__file__).resolve().parent
sys.path.insert(0,str(stage))
from distribute_snapshot import INSTALL
from seal_source_jobs import seal_jobs
blob=(stage/'source-packet.json.z').read_bytes()
archive=hashlib.sha256(blob).hexdigest()
manifest=json.loads((stage/'source-manifest.json').read_text())
assert archive==manifest['archive_sha256']
sealed,tasks=seal_jobs(json.loads((stage/'jobs-unsealed.json').read_text()),archive)
for name,value in [('jobs.json',json.dumps(sealed,indent=2)+chr(10)),('tasks.txt',tasks)]:
 with (stage/name).open('x') as stream:stream.write(value)
p=subprocess.run([sys.executable,'-c',INSTALL,archive],input=blob,capture_output=True,timeout=30)
assert p.returncode==0, 'local immutable install failed'
install=json.loads(p.stdout)
assert install['archive_sha256']==archive
with (stage/'head-install.json').open('x') as stream:json.dump(install,stream,indent=2)
root=pathlib.Path(install['snapshot'])
argv=[sys.executable,str(root/'scripts/reality/run_source_job.py'),base64.b64encode(json.dumps(sealed[0],separators=(',',':')).encode()).decode()]
p=subprocess.run(argv,capture_output=True,timeout=150)
(stage/'focused-run.stdout').write_bytes(p.stdout)
(stage/'focused-run.stderr').write_bytes(p.stderr)
receipts=list((root/'verification-results').glob('INTEGRATION-06MC-BROWSER-SMOKE-*.json.z'))
assert len(receipts)==1,'ambiguous focused evidence'
packed=receipts[0].read_bytes();receipt=json.loads(zlib.decompress(packed))
(stage/receipts[0].name).write_bytes(packed)
summary={'schema':1,'archive_sha256':archive,'runner_exit_code':p.returncode,'receipt':receipts[0].name,'receipt_sha256':hashlib.sha256(packed).hexdigest(),'all_expected':receipt['all_expected'],'source_same':receipt.get('source_unchanged'), 'command_results':[{k:v for k,v in row.items() if k not in ('stdout','stderr')} for row in receipt['commands']]}
with (stage/'focused-summary.json').open('x') as stream:json.dump(summary,stream,indent=2)
print(json.dumps(summary),flush=True)
for row in receipt['commands']:
 print(row.get('stdout','')[-18000:]);print(row.get('stderr','')[-18000:])
raise SystemExit(0 if p.returncode==0 and receipt['all_expected'] else 1)
