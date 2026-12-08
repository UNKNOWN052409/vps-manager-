import concurrent.futures,json,pathlib,platform
import release04_head as h
ph=h.digest(h.ROOT/'plan.json'); peers,rh=h.registry()
code="import json,os,pathlib,platform,sys,time; roots=list(pathlib.Path('/tmp').glob('omegavps-release04-'+sys.argv[1]+'-*')); jobs=[]; procs=[]\nfor d in roots:\n r=d/'result.json'; bins=[]\n for f in (d/'source/dist').glob('*'):\n  if f.is_file(): bins.append({'name':f.name,'bytes':f.stat().st_size,'mtime':f.stat().st_mtime})\n jobs.append({'root':str(d),'result':json.loads(r.read_text()) if r.is_file() else None,'binaries':bins,'build_log_tail':(d/'build.log').read_bytes()[-600:].decode(errors='replace') if (d/'build.log').is_file() else ''})\nfor p in pathlib.Path('/proc').iterdir():\n if not p.name.isdigit(): continue\n try:\n  words=(p/'cmdline').read_bytes().split(bytes([0])); prog=os.path.basename(words[0].decode(errors='replace')) if words else ''; cwd=os.readlink(p/'cwd')\n  if any(str(d) in cwd for d in roots) or (prog.startswith('python') and len(words)>1 and 'release04_worker' in words[1].decode(errors='replace')): procs.append({'pid':int(p.name),'program':prog,'cwd':cwd,'stat':(p/'stat').read_text()})\n except (OSError,ValueError): pass\nprint(json.dumps({'hostname':platform.node(),'observed_unix':time.time(),'jobs':jobs,'processes':procs}))"
def read(t):
 try: return {'peer':t,'observation':h.remote(t,code,[ph[:16]])}
 except Exception as e: return {'peer':t,'error':str(e)}
with concurrent.futures.ThreadPoolExecutor(max_workers=6) as pool: rows=list(pool.map(read,peers))
h.save(h.ROOT/'process-progress.json',{'registry_sha256':rh,'head_hostname':platform.node(),'rows':rows})
for r in rows:
 if r.get('observation',{}).get('jobs'): print(json.dumps(r),flush=True)
