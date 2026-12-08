"""Upload the frozen release04 milestone through the existing configured ms-sync only."""
import base64,hashlib,json,os,pathlib,platform,shutil,subprocess,time
C=pathlib.Path(__file__).resolve().parent
R=pathlib.Path('/root/projects/release04')
F=C/'frozen'
assert platform.node()=='vps-5a8c6940','unexpected head; no fallback'
reg=pathlib.Path('/root/mscompute/gradio-terminal/studios.json')
assert hashlib.sha256(reg.read_bytes()).hexdigest()=='ba5242df8d20a70a5cf7576e0c7da8e699ae7dd5eb413135d84a610e9240b0e6','registry changed'
def digest(p):return hashlib.sha256(p.read_bytes()).hexdigest()
def copy_checked(src,dst,expected=None):
 assert src.is_file() and not src.is_symlink(),str(src)
 assert src.stat().st_size<=30000000,'bounded file limit'
 if expected:assert digest(src)==expected,'source digest mismatch '+str(src)
 dst.parent.mkdir(parents=True,exist_ok=True)
 if dst.exists():assert digest(dst)==digest(src),'different existing staged file '+str(dst)
 else:shutil.copy2(src,dst)
 assert digest(dst)==digest(src)
prior=C/'ms-sync-receipt.json'
assert digest(prior)=='3d4a520c86d349b306f875292bbab2b19fdd4d69eea08b2cf03df71c7016bc5b','prior timeout receipt changed'
active=[]
for proc in pathlib.Path('/proc').iterdir():
 if not proc.name.isdecimal() or int(proc.name)==os.getpid():continue
 try:
  args=(proc/'cmdline').read_bytes().decode(errors='replace').split(chr(0))
  if any(a in ('rclone','/usr/local/bin/ms-sync') for a in args) and any('release04-milestone-control' in a for a in args):active.append({'pid':int(proc.name),'argv':args})
 except OSError:pass
assert not active,'existing milestone command still active; do not duplicate'
(C/'resume01-initial.json').write_text(json.dumps({'observed_unix':time.time(),'active_milestone_commands':active,'prior_receipt_sha256':digest(prior),'action':'resume configured Drive copy after confirmed terminal timeout; existing complete objects reused'},indent=2)+'\n')
report=json.loads((F/'handoff-report.json').read_text())
assert report['id']=='release-actual-04' and report['retained_count']==9
assert digest(F/'raw-manifest.json')==report['raw_manifest']['sha256']
for row in report['artifacts']:
 copy_checked(R/'retained'/row['artifact'],F/'retained'/row['artifact'],row['sha256'])
 assert (F/'retained'/row['artifact']).stat().st_size==row['bytes']
 copy_checked(R/'retained'/(row['artifact']+'.sha256'),F/'retained'/(row['artifact']+'.sha256'))
 copy_checked(R/row['receipt_relative'],F/row['receipt_relative'],row['receipt_sha256'])
for n in ('SHA256SUMS.txt','sha256sums.txt'):
 copy_checked(R/'retained'/n,F/'retained'/n,report['checksum_manifest_sha256'])
for n in ('source05.json','format-oracle05.json','plan.json','collection-final.json','strict-checksums-final.json','final-controller-v4-receipt.json'):
 copy_checked(R/n,F/'evidence'/n)
fail='receipts-final/node-11--nexus-server-windows-amd64.exe/result.json'
copy_checked(R/fail,F/fail,report['failed_first_windows_attempt']['receipt_sha256'])
files=[{'path':str(p.relative_to(F)),'bytes':p.stat().st_size,'sha256':digest(p)} for p in sorted(F.rglob('*')) if p.is_file()]
(C/'milestone-resume01-stage-manifest.json').write_text(json.dumps({'report_sha256':digest(F/'handoff-report.json'),'raw_manifest_sha256':digest(F/'raw-manifest.json'),'files':files},indent=2)+'\n')
started=time.time();log=C/'ms-sync-resume01.log';commands=[]
def run(argv):
 with log.open('ab') as out:
  p=subprocess.run(argv,stdout=out,stderr=subprocess.STDOUT,timeout=1800,env={**os.environ,'RCLONE_STATS':'30s','RCLONE_STATS_LOG_LEVEL':'ERROR'})
 commands.append({'argv':argv,'exit_code':p.returncode})
 return p.returncode
error=None
try:
 code=run(['/usr/local/bin/ms-sync','release04-milestone-control'])
 if code==0:code=run(['rclone','check',str(F),'gdrive:mscompute-projects/release04-milestone-control/frozen','--one-way'])
except Exception as e:error={'type':type(e).__name__,'message':str(e)};code=1
receipt={'schema':1,'started_unix':started,'finished_unix':time.time(),'head_hostname':platform.node(),'operation':'authorized release04-only Google Drive milestone through existing ms-sync','status':'SYNCED_AND_MILESTONE_FILES_CHECKED' if code==0 else 'SYNC_OR_CHECK_FAILED','exit_code':code,'commands':commands,'error':error,'drive_path':'gdrive:mscompute-projects/release04-milestone-control/frozen','artifact_count':9,'report_sha256':digest(F/'handoff-report.json'),'raw_manifest_sha256':digest(F/'raw-manifest.json'),'stage_manifest_sha256':digest(C/'milestone-resume01-stage-manifest.json'),'helper_sha256':digest(pathlib.Path(__file__)),'configured_ms_sync_sha256':digest(pathlib.Path('/usr/local/bin/ms-sync')),'log_sha256':digest(log),'all_local_raw_evidence_uploaded':False,'sync_exclusions':'existing ms-sync excludes dist, build, log, tmp, caches and git; retained artifacts and bounded JSON receipts staged explicitly'}
raw=(json.dumps(receipt,indent=2)+'\n').encode();(C/'ms-sync-resume01-receipt.json').write_bytes(raw)
print(json.dumps({'receipt_sha256':hashlib.sha256(raw).hexdigest(),'receipt_base64':base64.b64encode(raw).decode(),'log_base64':base64.b64encode(log.read_bytes()).decode(),'stage_manifest_sha256':receipt['stage_manifest_sha256']}),flush=True)
raise SystemExit(code)
