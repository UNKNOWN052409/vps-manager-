"""Read only release04 worker progress over authenticated registered peer SSH."""
import concurrent.futures,json,pathlib,platform
import release04_head as h
p=json.loads((h.ROOT/'plan.json').read_bytes()); ph=h.digest(h.ROOT/'plan.json'); peers,rh=h.registry()
code="import json,pathlib,platform,sys; out=[]\nfor d in pathlib.Path('/tmp').glob('omegavps-release04-'+sys.argv[1]+'-*'):\n r=d/'result.json'; logs={}\n for f in d.glob('*.log'):\n  if f.is_file() and not f.is_symlink(): logs[f.name]={'bytes':f.stat().st_size,'tail':f.read_bytes()[-700:].decode(errors='replace')}\n out.append({'root':str(d),'receipt':json.loads(r.read_text()) if r.is_file() else None,'logs':logs})\nprint(json.dumps({'hostname':platform.node(),'jobs':out}))"
def read(t):
 try: return {'peer':t,'observation':h.remote(t,code,[ph[:16]])}
 except Exception as e: return {'peer':t,'error':str(e)}
with concurrent.futures.ThreadPoolExecutor(max_workers=6) as pool: rows=list(pool.map(read,peers))
result={'head_hostname':platform.node(),'registry_sha256':rh,'rows':rows}; h.save(h.ROOT/'progress.json',result)
for r in rows:
 for j in r.get('observation',{}).get('jobs',[]):
  print(json.dumps({'peer':r['peer']['name'],'artifact':j['root'].split(ph[:16]+'-',1)[-1],'status':j['receipt']['status'] if j['receipt'] else 'IN_PROGRESS','error':j['receipt'].get('error') if j['receipt'] else None,'logs':j['logs']}),flush=True)
