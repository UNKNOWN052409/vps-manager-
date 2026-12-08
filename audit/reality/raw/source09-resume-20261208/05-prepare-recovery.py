import os,platform,pathlib,json,hashlib,time,shutil,stat
expected="vps-5a8c6940"
assert platform.node()==expected and os.geteuid()==0, 'EXPECTED_AUTHENTICATED_HEAD_REQUIRED'
base=pathlib.Path('/root/projects').resolve()
dest=base/"source09-r26-recovery-20261208-a550ca72"
assert dest.parent==base and not dest.exists()
sources=[base/"reality-application09-20261208-0302e2af",base/"reality-application09-20261208-0302e2af-regressions"]
assert (sources[0]/'application09-20261208-0302e2af-result.json').is_file()
assert (sources[1]/'execution.json').is_file()
for source in sources:
 assert source.is_dir() and not source.is_symlink()
 for p in source.rglob('*'):
  assert not p.is_symlink() and (p.is_file() or p.is_dir()), 'UNSAFE_RECOVERY_ENTRY'
dest.mkdir(mode=0o700)
rows=[]
for source in sources:
 label='application' if source==sources[0] else 'regressions'
 for p in sorted(source.rglob('*')):
  rel=pathlib.Path(label)/p.relative_to(source); target=dest/rel
  if p.is_dir(): target.mkdir(parents=True,exist_ok=True,mode=0o700);continue
  before=p.stat(); data=p.read_bytes(); after=p.stat()
  assert (before.st_size,before.st_mtime_ns,before.st_ino)==(after.st_size,after.st_mtime_ns,after.st_ino), 'SOURCE_RECEIPT_CHANGED_DURING_COPY'
  target.parent.mkdir(parents=True,exist_ok=True,mode=0o700)
  with target.open('xb') as f:f.write(data)
  rows.append({'path':rel.as_posix(),'remote_original':str(p),'bytes':len(data),'sha256':hashlib.sha256(data).hexdigest()})
manifest={'schema':1,'task':'R26-SOURCE09-VALIDATION','mode':'RECOVER_EXISTING_ONLY','head':platform.node(),'uid':os.geteuid(),'copied_at_unix':time.time(),'remote_directory':str(dest),'originals_modified':False,'files':rows}
with (dest/'recovery-manifest.json').open('x') as f:json.dump(manifest,f,indent=2);f.write(chr(10))
a=json.loads((dest/'application/application09-20261208-0302e2af-result.json').read_text())
b=json.loads((dest/'regressions/execution.json').read_text())
print(json.dumps({'schema':1,'recovery_directory':str(dest),'files':len(rows),'bytes':sum(r['bytes'] for r in rows),'application':a,'regressions':b},sort_keys=True))
