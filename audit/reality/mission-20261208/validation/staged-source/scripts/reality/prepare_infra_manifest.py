"""Bind a local verification build to its formatted input files and ELF bytes."""
import hashlib,json,os,pathlib,sys
root=pathlib.Path.cwd()
def sha(p):return hashlib.sha256(p.read_bytes()).hexdigest()
files={}
for module in ('nexus','sentry','protocol'):
 for p in (root/module).rglob('*'):
  if p.is_file() and (p.suffix=='.go' or p.name in ('go.mod','go.sum') or p.suffix in ('.html','.js')):
   files[p.relative_to(root).as_posix()]=sha(p)
manifest={'schema':1,'build_id':sys.argv[1],'binaries':{n:{'sha256':sha(root/'bin'/n)} for n in ('nexus','sentry')},'source_files':files,'build':{'flags':['go','build','-trimpath'],'environment':{k:os.environ.get(k) for k in ('GOFLAGS','GOMAXPROCS')},'scope':'ephemeral verification binaries; no release or deployment attestation'}}
with open('infra-build.json','x') as stream:json.dump(manifest,stream,indent=2,sort_keys=True)
print(json.dumps({'build_id':manifest['build_id'],'source_count':len(files),'binary_hashes':manifest['binaries']}))
