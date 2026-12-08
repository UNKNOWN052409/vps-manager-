"""Inspect existing release04 artifacts without compiling or executing them."""
import base64,hashlib,json,os,pathlib,platform,stat,subprocess,sys,time,zlib
P=pathlib.Path
def sha(b): return hashlib.sha256(b).hexdigest()
def digest(p):
 h=hashlib.sha256()
 with open(p,'rb') as f:
  for b in iter(lambda:f.read(1048576),b''):h.update(b)
 return h.hexdigest()
def save(p,v):p.write_text(json.dumps(v,indent=2,sort_keys=True)+'\n')
def main():
 bundle=json.loads(zlib.decompress(P(sys.argv[1]).read_bytes())); planraw=base64.b64decode(bundle['plan']);plan=json.loads(planraw);ph=sha(planraw);artifact=sys.argv[2];suffix=sys.argv[3];head=sys.argv[4];expected=sys.argv[5];root=P('/tmp/omegavps-release04-'+ph[:16]+'-'+artifact+suffix)
 if platform.node()!=expected or platform.node()==head:raise RuntimeError('authenticated recovery identity mismatch')
 if root.is_symlink() or not root.is_dir():raise RuntimeError('owned build root absent')
 result=root/'recovered-result.json'
 if result.is_file(): print(result.read_text());return
 tree=root/'source';output=tree/'dist'/artifact
 # Do not race a still-active build. No process is signalled or killed.
 active=[]
 for p in P('/proc').iterdir():
  if not p.name.isdigit() or int(p.name)==os.getpid():continue
  try:
   cwd=os.readlink(p/'cwd');words=(p/'cmdline').read_bytes().split(bytes([0]));name=os.path.basename(words[0].decode(errors='replace')) if words else ''
   if cwd.startswith(str(tree)) and name in ('go','compile','link','gcc','cc1','cgo'):active.append({'pid':int(p.name),'program':name})
  except (OSError,ValueError):pass
 if active:print(json.dumps({'status':'PENDING_ACTIVE_BUILD','root':str(root),'active':active}));return
 if output.is_symlink() or not output.is_file() or output.stat().st_size<=0:print(json.dumps({'status':'PENDING_NO_ARTIFACT','root':str(root)}));return
 srcraw=base64.b64decode(bundle['source']);oraw=base64.b64decode(bundle['oracle']);src=json.loads(srcraw);oracle=json.loads(oraw);finals=oracle['final_source_sha256'];item=next(m for m in plan['matrix'] if m['artifact']==artifact)
 assert sha(srcraw)==plan['source_manifest_sha256'] and sha(oraw)==plan['format_oracle_sha256']
 before={p:digest(tree/p) for p in sorted(finals)}
 if before!=finals:raise RuntimeError('recovered source differs from oracle')
 if json.loads((root/'final-source-map.json').read_text())!=finals:raise RuntimeError('persisted pre-build source map mismatch')
 go=P.home()/'.cache/codex-go-1.26.3/go/bin/go';fmt=go.with_name('gofmt')
 if digest(go)!=plan['expected_go_sha256'] or digest(fmt)!=plan['expected_gofmt_sha256']:raise RuntimeError('recovery pinned tool mismatch')
 original_env=json.loads((root/'go-env.log').read_text());env=os.environ.copy()
 for k in ('GOFLAGS','GOWORK','CGO_ENABLED','GOOS','GOARCH','GOROOT','GOENV'):env.pop(k,None)
 env.update(GOFLAGS='-p=2',GOMAXPROCS='2',GOTOOLCHAIN='local',GOPROXY='off',GOENV='off',GOOS=item['goos'],GOARCH=item['goarch'],PATH=str(go.parent)+':'+env.get('PATH',''))
 recdir=root/'recovery';recdir.mkdir(exist_ok=True);commands=[]
 for label,argv in [('go-version',[str(go),'version']),('build-info',[str(go),'version','-m',str(output)]),('mod-verify',[str(go),'mod','verify'])]:
  start=time.time();p=subprocess.run(argv,cwd=tree/item['module'],env=env,capture_output=True,timeout=180);log=recdir/(label+'.log');log.write_bytes(p.stdout+p.stderr);commands.append({'label':label,'argv':argv,'cwd':str(tree/item['module']),'started_unix':start,'finished_unix':time.time(),'exit_code':p.returncode,'log':str(log),'log_sha256':digest(log),'log_bytes':log.stat().st_size})
  if p.returncode:raise RuntimeError('recovery '+label+' failed')
 after={p:digest(tree/p) for p in sorted(finals)}
 if after!=finals:raise RuntimeError('source changed during recovery')
 info=(recdir/'build-info.log').read_text();flags='-s -w -X main.Version='+plan['version']+' -X main.BuildTime='+plan['build_time_utc']
 if flags not in info or 'GOOS='+item['goos'] not in info or 'GOARCH='+item['goarch'] not in info:raise RuntimeError('binary build-info matrix/flags mismatch')
 original_logs=[]
 for f in root.glob('*.log'):
  if f.is_symlink() or not f.is_file():raise RuntimeError('unsafe original log')
  original_logs.append({'path':str(f),'sha256':digest(f),'bytes':f.stat().st_size})
 existing=json.loads((root/'result.json').read_text()) if (root/'result.json').is_file() else None
 receipt={'schema':1,'id':'release-actual-04','status':'ARTIFACT_VALIDATED_COMPILE_EXIT_UNKNOWN','artifact':artifact,'target':item,'hostname':platform.node(),'root':str(root),'plan_sha256':ph,'recovery_helper_sha256':sys.argv[6],'worker_helper_sha256':sys.argv[7],'recovered_unix':time.time(),'original_build_exit_code':existing['commands'][-2]['exit_code'] if existing and existing.get('status')=='PASS' else None,'original_worker_receipt_status':existing.get('status') if existing else 'MISSING_AFTER_MSC_WAIT_TIMEOUT','original_go_child_completion':'binary materialized and no related Go processes at recovery; parent build exit was not captured','original_build_argv_from_sealed_helper':[str(go),'build','-ldflags='+flags,'-o','../dist/'+artifact,item['pkg']],'original_build_argv_evidence':'derived from hash-bound dispatched helper and corroborated by real binary build-info; parent exit not reconstructed','environment_original_go_env':original_env,'commands':commands,'original_logs':original_logs,'original_artifact_stat':{'size_bytes':output.stat().st_size,'mtime_unix':output.stat().st_mtime,'ctime_unix':output.stat().st_ctime},'owned_root_stat':{'mtime_unix':root.stat().st_mtime,'ctime_unix':root.stat().st_ctime},'related_build_processes_at_recovery':active,'observation_time_unix':time.time(),'source':{'copied_file_count':len(finals),'format_path_count':len(src['format_paths']),'all_final_files_match_oracle':True,'final_source_map_sha256':sha(json.dumps(finals,sort_keys=True,separators=(',',':')).encode()),'source_manifest_sha256':sha(srcraw),'format_oracle_sha256':sha(oraw),'archive_sha256_reference':plan['source_archive_sha256'],'compressed_archive_rehashed':False,'pre_build_persisted_source_map_matches':True,'post_build_recovery_source_matches':True},'tools':{'go':str(go),'go_sha256':digest(go),'gofmt':str(fmt),'gofmt_sha256':digest(fmt),'version':(recdir/'go-version.log').read_text().strip()},'artifact_result':{'path':str(output),'bytes':output.stat().st_size,'sha256':digest(output)},'build_info':info,'script_invoked':False,'scope':'actual existing artifact validation and metadata inspection; no compilation rerun or binary execution; original compiler exit remains unknown'}
 save(result,receipt);print(json.dumps({'status':receipt['status'],'artifact':artifact,'receipt':str(result),'sha256':receipt['artifact_result']['sha256'],'bytes':receipt['artifact_result']['bytes']}),flush=True)
if __name__=='__main__':main()
