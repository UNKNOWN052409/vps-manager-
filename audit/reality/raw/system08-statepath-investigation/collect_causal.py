import base64,contextlib,hashlib,json,pathlib,sys,time,zlib
stage=pathlib.Path(__file__).resolve().parent
sys.path.insert(0,str(stage))
from collect_source_results import collect
batch=sys.stdin.buffer.read(32*1024*1024+1)
if len(batch)>32*1024*1024:raise ValueError('batch output bound exceeded')
with (stage/'batch.stdout').open('xb') as f:f.write(batch)
contracts=json.loads((stage/'contracts-unsealed.json').read_text())
rows=[]
for row in contracts:
 with contextlib.redirect_stdout(sys.stderr):ok=collect(row['archive_sha256'],str(stage/row['variant']/'receipts'))
 rows.append({'variant':row['variant'],'archive_sha256':row['archive_sha256'],'collection_all_targets_ok':ok})
result={'schema':1,'finished_unix':time.time(),'variants':rows,'scope':'transport only; independently reconcile actual roots and source/job bytes; preserve failures and duplicates'}
with (stage/'transport.json').open('x') as f:f.write(json.dumps(result,indent=2)+chr(10))
files={}
allowed=[stage/'jobs.json',stage/'tasks.txt',stage/'batch.stdout',stage/'transport.json']
for variant in ('red','green'):
 allowed.extend((stage/variant).glob('snapshot-distribution.json'))
 allowed.extend((stage/variant/'receipts').glob('*'))
for path in allowed:
 if not path.is_file():continue
 data=path.read_bytes()
 if len(data)>16*1024*1024:raise ValueError('returned evidence exceeds bound')
 files[path.relative_to(stage).as_posix()]={'bytes':len(data),'sha256':hashlib.sha256(data).hexdigest(),'data':base64.b64encode(data).decode()}
bundle=zlib.compress(json.dumps({'schema':1,'files':files},separators=(',',':')).encode(),9)
print('SYSTEM08_STATEPATH_BUNDLE_Z '+base64.b64encode(bundle).decode(),flush=True)
