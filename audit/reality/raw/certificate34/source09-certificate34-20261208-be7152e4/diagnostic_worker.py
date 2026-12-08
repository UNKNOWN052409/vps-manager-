import importlib.util,json,os,re,secrets,socket,ssl,sys,time
from pathlib import Path
spec=importlib.util.spec_from_file_location('probe',Path(__file__).with_name('capture_probe.py'))
p=importlib.util.module_from_spec(spec);spec.loader.exec_module(p)
meta=json.loads(Path('/packet/metadata.json').read_text());ev=p.Evidence(meta);ps=p.Processes(ev,Path('/work/artifacts'))
result={'schema':1,'scope':'minimal real SOURCE09 Nexus startup; Sentry deliberately not started','mode':meta['mode'],'started_unix':time.time(),'checks':{},'sentry_started':False}
def check(name,fn):
 try:
  value=fn();result['checks'][name]={'status':'PASS','observed':value};return value
 except Exception as e:
  result['checks'][name]={'status':'FAIL','type':type(e).__name__,'reason':str(e)[:1200]};return None
try:
 result['checks']['isolation']={'status':'PASS','observed':p.isolation(meta)}
 status=Path('/proc/self/status').read_text();fields=dict(line.split(':',1) for line in status.splitlines() if ':' in line)
 p.require(os.getuid()>0 and os.geteuid()>0 and not os.getgroups() and int(fields['CapEff'],16)==int(fields['CapPrm'],16)==0,'rootless identity/capability gate')
 result['rootless']={'uid':os.getuid(),'euid':os.geteuid(),'gid':os.getgid(),'groups':os.getgroups(),'CapEff':0,'CapPrm':0}
 nexus_id='probe-'+secrets.token_hex(6);admin=secrets.token_hex(32);port=p.free_port();cwd=Path('/work/nexus')
 additions={'BIND_HOST':'127.0.0.1','NEXUS_PORT':str(port),'NEXUS_ID':nexus_id,'NEXUS_IS_PRIMARY':'false','NEXUS_AUTH_TOKEN':admin,'OMEGAVPS_SIGNING_KEY':secrets.token_hex(32),'JWT_HMAC_SECRET':secrets.token_hex(32),'LB_PORT':str(p.free_port()),'BW_PROXY_PORT':str(p.free_port()),'BOND_PORT':str(p.free_port(True)),'GOSSIP_BIND':'127.0.0.1:%d'%p.free_port(True),'FABRIC_BONDING_ENABLED':'false','RAFT_ENABLED':'false','FABRIC_STATE_DIR':'/work/nexus/state','NEXUS_DATA_DIR':'/work/nexus/data','FABRIC_BACKUP_DIR':'/work/nexus/backups'}
 process,_=ps.start('nexus',Path('/packet/nexus'),cwd,additions)
 identity=check('binary_identity',lambda:p.bounded_wait(lambda: p.proc_identity(process.pid) if p.proc_identity(process.pid).get('exe_sha256')==meta['binaries']['nexus']['sha256'] else False,2,'exact frozen Nexus'))
 legacy=cwd/('data_'+nexus_id)/'nexus-cert.pem';actual=Path(additions['FABRIC_STATE_DIR'])/'data'/nexus_id/'nexus-cert.pem'
 result['paths']={'legacy':str(legacy),'source09_configured':str(actual),'source09_rule':'filepath.Join(fabricStateBase(), "data", nexusID, "nexus-cert.pem")','FABRIC_STATE_DIR':additions['FABRIC_STATE_DIR'],'NEXUS_DATA_DIR':additions['NEXUS_DATA_DIR']}
 start=time.monotonic()
 if meta['mode']=='legacy':
  check('legacy_certificate_wait',lambda:p.bounded_wait(lambda:legacy.is_file() and legacy.stat().st_size>0,20,'Nexus public certificate'))
 else:
  selected=p.nexus_certificate_path(cwd,nexus_id,additions)
  p.require(selected==actual,'repaired path differs from frozen production startup')
  check('configured_certificate_wait',lambda:p.bounded_wait(lambda:selected.is_file() and selected.stat().st_size>0,20,'Nexus public certificate'))
 result['certificate_wait_seconds']=round(time.monotonic()-start,4)
 result['paths'].update(legacy_exists=legacy.is_file(),configured_exists=actual.is_file(),certificate_paths=[str(x) for x in cwd.rglob('nexus-cert.pem')])
 if actual.is_file():
  api=p.API(port,actual,admin,ev)
  def health():
   p.require(process.poll() is None,'Nexus exited before health');code,body,_=api.request('/health',token=None,timeout=1);p.positive_json(code,body);p.require(body.get('status')=='ok' and body.get('nexus_id')==nexus_id,'wrong real Nexus identity');return {'http_status':code,'nexus_id':body['nexus_id'],'certificate_sha256':p.digest(actual),'hostname_verification':api.context.check_hostname,'verify_mode':int(api.context.verify_mode)}
  check('verified_tls_health',lambda:p.bounded_wait(health,12,'verified TLS health'))
  def reject_untrusted():
   context=ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
   try:
    with socket.create_connection(('127.0.0.1',port),timeout=2) as raw:
     with context.wrap_socket(raw,server_hostname='localhost'):pass
   except ssl.SSLCertVerificationError:return {'untrusted_certificate_rejected':True}
   raise AssertionError('untrusted TLS accepted')
  check('untrusted_tls_rejected',reject_untrusted)
 result['nexus_alive_before_cleanup']=process.poll() is None
 ps.capture_logs('startup_deadline_before_cleanup')
except Exception as e:result['abort']={'type':type(e).__name__,'reason':str(e)[:1500]}
finally:
 check('cleanup',ps.cleanup)
 result['processes']=ev.data['processes'];result['events']=ev.data['events'];result['finished_unix']=time.time();result['counts']={s:sum(c['status']==s for c in result['checks'].values()) for s in ('PASS','FAIL')};result['denominator']=len(result['checks']);result['exit_code']=1 if result.get('abort') or result['counts']['FAIL'] else 0
 Path('/work/artifacts/startup-result.json').write_text(json.dumps(result,indent=2,sort_keys=True)+'\n')
 print(json.dumps(result));sys.exit(result['exit_code'])
