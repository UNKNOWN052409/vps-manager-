"""Recover real release04 binaries after MSC parent wait timeout, without rebuilding."""
import base64,concurrent.futures,json,pathlib,platform,shlex,subprocess,time
import release04_head as h
root=h.ROOT;plan=json.loads((root/'plan.json').read_text());ph=h.digest(root/'plan.json');targets,rh=h.registry();helper=root/'release04_recover_worker.py';hh=h.digest(helper);rounddir=root/'rounds'/('recovery-'+str(time.time_ns()));rounddir.mkdir(parents=True)
code="import json,pathlib,platform,sys; rows=[]\nfor d in pathlib.Path('/tmp').glob('omegavps-release04-'+sys.argv[1]+'-*'):\n if d.is_dir() and not d.is_symlink(): rows.append(str(d))\nprint(json.dumps({'hostname':platform.node(),'roots':rows}))"
helper_remote='/tmp/omegavps-release04-recovery-'+hh[:16]+'.py';blob=helper.read_bytes()
installer="import hashlib,pathlib,sys; b=sys.stdin.buffer.read(100000); assert hashlib.sha256(b).hexdigest()==sys.argv[1]; p=pathlib.Path(sys.argv[2]); assert not p.is_symlink() and (not p.exists() or p.read_bytes()==b)\nif not p.exists():p.write_bytes(b)\nprint(sys.argv[1])"
def process(t):
 rec={'peer':t,'observations':[]}
 try:
  data=h.remote(t,code,[ph[:16]]);rec['hostname']=data['hostname']; assert data['hostname'] in plan['prior_runtime_names'][t['name']]
  if not data['roots']:return rec
  p=subprocess.run(['ssh','-T','-p','2222',*h.SSH,'ms-terminal@'+t['host'],shlex.join(['python3','-c',installer,hh,helper_remote])],input=blob,capture_output=True,timeout=45); assert p.returncode==0 and p.stdout.decode().strip()==hh
  for d in data['roots']:
   name=d.split(ph[:16]+'-',1)[-1];suffix='-retry02' if name.endswith('-retry02') else '';artifact=name.removesuffix(suffix) if suffix else name
   if artifact not in {m['artifact'] for m in plan['matrix']}:raise RuntimeError('unexpected owned artifact')
   # The failed original Windows attempt has no artifact; inspect retry02 instead.
   if artifact=='nexus-server-windows-amd64.exe' and not suffix:continue
   folder='/tmp/omegavps-release04-retry02-input-'+ph[:16] if suffix else '/tmp/omegavps-release04-input-'+ph[:16]
   wh='32c95801823d5545c304d98be4f8cd53fa9c6144a9de3945e2752d87b47defca' if suffix else 'c8e9907ac549126f71cece9b1ad1c89468c0a6d0b5e3342f558b6ecf140fe4a1'
   argv=['python3',helper_remote,folder+'/bundle.json.z',artifact,suffix,platform.node(),data['hostname'],hh,wh]
   start=time.time();p=subprocess.run(['ssh','-T','-p','2222',*h.SSH,'ms-terminal@'+t['host'],shlex.join(argv)],capture_output=True,timeout=240)
   stdout=p.stdout.decode(errors='replace');stderr=p.stderr.decode(errors='replace');record={'root':d,'argv':argv,'started_unix':start,'finished_unix':time.time(),'exit_code':p.returncode,'stdout':stdout,'stderr':stderr};rec['observations'].append(record)
   print(json.dumps({'peer':t['name'],'artifact':artifact,'recovery_exit':p.returncode,'result':stdout[-500:],'error':stderr[-300:]}),flush=True)
 except Exception as e:rec.update(error_type=type(e).__name__,error=str(e))
 return rec
with concurrent.futures.ThreadPoolExecutor(max_workers=6) as pool: rows=list(pool.map(process,targets))
h.save(rounddir/'recovery-transport.json',{'schema':1,'head_hostname':platform.node(),'head_registry_sha256':rh,'helper_sha256':hh,'plan_sha256':ph,'results':rows,'scope':'metadata/hash/source recovery checks only; original compile exits remain unknown'})
print(json.dumps({'recovery_round':str(rounddir),'peers_with_observations':sum(bool(x['observations']) for x in rows),'transport_errors':sum('error' in x for x in rows)}),flush=True)
