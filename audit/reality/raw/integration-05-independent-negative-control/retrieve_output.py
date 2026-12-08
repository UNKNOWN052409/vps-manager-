"""Retrieve existing node04 artifacts only; never rerun reconciliation or tests."""
import base64,hashlib,json,pathlib,shlex,subprocess,zlib
root=pathlib.Path(__file__).resolve().parent
remote_code="""
import base64,hashlib,json,pathlib,zlib
root=pathlib.Path('/tmp/mscompute/omegavps-independent-negative-control-20261207-05/output')
if root.is_symlink() or not root.is_dir():raise ValueError('missing existing output')
files={};total=0
for p in sorted(root.rglob('*')):
 if p.is_symlink():raise ValueError('symlink output')
 if not p.is_file():continue
 if p.stat().st_size>2*1024*1024:raise ValueError('oversized output')
 data=p.read_bytes();total+=len(data)
 if total>8*1024*1024 or len(files)>=32:raise ValueError('output bounds exceeded')
 files[p.relative_to(root).as_posix()]={'sha256':hashlib.sha256(data).hexdigest(),'bytes':len(data),'base64':base64.b64encode(data).decode()}
print(base64.b64encode(zlib.compress(json.dumps({'remote_directory':str(root),'files':files},separators=(',',':')).encode())).decode())
"""
argv=['ssh','-o','BatchMode=yes','-o','ConnectTimeout=10','-p','2222','ms-terminal@ms-mw-4.tail42abc9.ts.net','python3 -c '+shlex.quote(remote_code)]
p=subprocess.run(argv,capture_output=True,timeout=45,check=False)
if p.returncode:raise RuntimeError('existing-artifact retrieval exit '+str(p.returncode))
raw=base64.b64decode(p.stdout.strip(),validate=True)
if len(raw)>8*1024*1024:raise ValueError('oversized bundle')
result=json.loads(zlib.decompress(raw));output=root/'output';output.mkdir(exist_ok=False)
for name,item in result['files'].items():
 pure=pathlib.PurePosixPath(name)
 if pure.is_absolute() or '..' in pure.parts or str(pure)!=name or ':' in name or '\\' in name:raise ValueError('unsafe output path')
 data=base64.b64decode(item['base64'],validate=True)
 if len(data)!=item['bytes'] or hashlib.sha256(data).hexdigest()!=item['sha256']:raise ValueError('retrieval digest mismatch')
 target=output/name;target.parent.mkdir(parents=True,exist_ok=True)
 with target.open('xb') as f:f.write(data)
with (root/'retrieval-bundle.json.z').open('xb') as f:f.write(raw)
receipt={'schema':1,'transport':'head installed SSH identity; read-only existing artifact export','target':'node-04','registered_endpoint_observed_by_offload':'ms-mw-4.tail42abc9.ts.net','remote_directory':result['remote_directory'],'files':[{k:v for k,v in item.items() if k!='base64'}|{'file':name} for name,item in result['files'].items()],'bundle_sha256':hashlib.sha256(raw).hexdigest(),'component_jobs_rerun':False,'reconciler_rerun':False,'ssh_exit_code':p.returncode,'ssh_stderr_bytes':len(p.stderr),'retrieval_helper_sha256':hashlib.sha256(pathlib.Path(__file__).read_bytes()).hexdigest()}
with (root/'retrieval-receipt.json').open('x') as f:json.dump(receipt,f,indent=2)
print(json.dumps({'retrieved_files':len(receipt['files']),'bundle_sha256':receipt['bundle_sha256'],'component_jobs_rerun':False,'reconciler_rerun':False}))
