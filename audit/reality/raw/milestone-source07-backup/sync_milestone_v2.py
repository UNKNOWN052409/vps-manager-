import hashlib,json,pathlib,subprocess,time
stage=pathlib.Path(__file__).resolve().parent
manifest_path=stage/'manifest.json'
manifest=json.loads(manifest_path.read_text())
for item in manifest['files']:
 p=stage/item['path']
 if p.stat().st_size!=item['bytes'] or hashlib.sha256(p.read_bytes()).hexdigest()!=item['sha256']:raise ValueError('milestone file mismatch')
started=time.time()
with (stage/'sync.stdout.txt').open('xb') as out,(stage/'sync.stderr.txt').open('xb') as err:
 p=subprocess.run(['ms-sync',stage.name],stdout=out,stderr=err,timeout=180)
with (stage/'check.stdout.txt').open('xb') as out,(stage/'check.stderr.txt').open('xb') as err:
 q=subprocess.run(['rclone','check',str(stage),'gdrive:mscompute-projects/'+stage.name,'--one-way','--checksum','--include','/manifest.json','--include','/reports/**','--include','/actual-source07-live-probe/**','--include','/source07-affected-regressions/**','--include','/source07-format-oracle/**','--exclude','*','--checkers','16','--combined',str(stage/'check-combined.txt'),'--log-level','INFO'],stdout=out,stderr=err,timeout=180) if p.returncode==0 else None
receipt={'schema':1,'scope':manifest['scope'],'manifest_sha256':hashlib.sha256(manifest_path.read_bytes()).hexdigest(),'verified_files_before_sync':len(manifest['files']),'bytes_before_sync':sum(x['bytes'] for x in manifest['files']),'destination':'gdrive:mscompute-projects/'+stage.name,'sync_exit_code':p.returncode,'check_exit_code':None if q is None else q.returncode,'started_unix':started,'finished_unix':time.time(),'status':'REMOTE_CHECK_PASS' if p.returncode==0 and q and q.returncode==0 else 'BACKUP_NOT_ACCEPTED'}
(stage/'backup-receipt.json').write_text(json.dumps(receipt,indent=2)+'\n')
print(json.dumps(receipt),flush=True)
raise SystemExit(0 if receipt['status']=='REMOTE_CHECK_PASS' else 2)
