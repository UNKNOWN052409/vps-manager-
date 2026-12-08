#!/usr/bin/env python3
"""Immutable05 build on one registered peer; head transfer and private infrastructure03."""
import base64,hashlib,json,os,platform,pwd,re,selectors,shlex,shutil,signal,stat,subprocess,sys,tarfile,tempfile,time
from pathlib import Path
RUN='infrastructure03-20261207-cfb3d6c4'
ARCHIVE='bb5b60199122cce9a5173d799f8d5d4ec66a613974736e4c6d55142445696362'
ORACLE='888b8f335dc5e6ea5bbab583b86e9f61ca0758b84d7475f8fadd2f1a11d84292'
PEER_B64='aW1wb3J0IGJhc2U2NCxoYXNobGliLGpzb24sb3MscGF0aGxpYixwbGF0Zm9ybSxyZXNvdXJjZSxzaHV0aWwsc2lnbmFsLHN1YnByb2Nlc3Msc3lzLHRhcmZpbGUsdGVtcGZpbGUsdGltZSx6bGliCmZyb20gcGF0aGxpYiBpbXBvcnQgUGF0aApSVU49J2luZnJhc3RydWN0dXJlMDMtMjAyNjEyMDctY2ZiM2Q2YzQnCkVYUEVDVEVEPSdiYjViNjAxOTkxMjJjY2U5YTUxNzNkNzk5ZjhkNWQ0ZWM2NmE2MTM5NzQ3MzZlNGM2ZDU1MTQyNDQ1Njk2MzYyJwpPUkFDTEU9Jzg4OGI4ZjMzNWRjNWU2ZWE1YmJhYjU4M2I4NmU5ZjYxY2EwNzU4Yjg0ZDc0NzVmOGZhZGQyZjFhMTFkODQyOTInCnJvb3Q9UGF0aCh0ZW1wZmlsZS5ta2R0ZW1wKHByZWZpeD1SVU4rJy0nLGRpcj0nL3RtcCcpKTtvcy5jaG1vZChyb290LDBvNzAwKQpyZWNlaXB0PXsnc2NoZW1hJzoxLCdydW5faWQnOlJVTiwnc3RhdHVzJzonQkxPQ0tFRCcsJ25vZGUnOnBsYXRmb3JtLm5vZGUoKSwnc3RhcnRlZF91bml4Jzp0aW1lLnRpbWUoKSwnYXJjaGl2ZV9zaGEyNTYnOkVYUEVDVEVELCdjb21tYW5kcyc6W10sJ3Jvb3QnOnN0cihyb290KSwnYXBwbGljYXRpb25fbGF1bmNoZXMnOjAsJ2Rvd25sb2Fkcyc6RmFsc2UsJ2luc3RhbGxzJzpGYWxzZX0KZGVmIHNoYShwKToKIGg9aGFzaGxpYi5zaGEyNTYoKQogd2l0aCBwLm9wZW4oJ3JiJykgYXMgZjoKICBmb3IgYmxvY2sgaW4gaXRlcihsYW1iZGE6Zi5yZWFkKDEwNDg1NzYpLGInJyk6aC51cGRhdGUoYmxvY2spCiByZXR1cm4gaC5oZXhkaWdlc3QoKQpkZWYgd3JpdGVqKG5hbWUsdmFsdWUpOgogd2l0aCAocm9vdC9uYW1lKS5vcGVuKCd4JykgYXMgZjpqc29uLmR1bXAodmFsdWUsZixpbmRlbnQ9Mixzb3J0X2tleXM9VHJ1ZSk7Zi53cml0ZShjaHIoMTApKQpkZWYgY29tbWFuZChsYWJlbCxhcmdzLGN3ZCx0aW1lb3V0PTQ4MCk6CiBzdGFydGVkPXRpbWUubW9ub3RvbmljKCk7b3V0PXJvb3QvKGxhYmVsKycuc3Rkb3V0LmxvZycpO2Vycj1yb290LyhsYWJlbCsnLnN0ZGVyci5sb2cnKQogZGVmIGJvdW5kKCk6CiAgb3MudW1hc2soMG8wNzcpCiAgaWYgbGVuKG9zLnNjaGVkX2dldGFmZmluaXR5KDApKT4yOm9zLnNjaGVkX3NldGFmZmluaXR5KDAsc2V0KHNvcnRlZChvcy5zY2hlZF9nZXRhZmZpbml0eSgwKSlbOjJdKSkKICByZXNvdXJjZS5zZXRybGltaXQocmVzb3VyY2UuUkxJTUlUX0ZTSVpFLCgxNioxMDI0KjEwMjQsMTYqMTAyNCoxMDI0KSkgaWYgbGFiZWw9PSdnb2ZtdCcgZWxzZSBOb25lCiB3aXRoIG91dC5vcGVuKCd4YicpIGFzIHN0ZG91dCxlcnIub3BlbigneGInKSBhcyBzdGRlcnI6CiAgcD1zdWJwcm9jZXNzLlBvcGVuKGFyZ3MsY3dkPXN0cihjd2QpLHN0ZGluPXN1YnByb2Nlc3MuREVWTlVMTCxzdGRvdXQ9c3Rkb3V0LHN0ZGVycj1zdGRlcnIsZW52PWVudixzdGFydF9uZXdfc2Vzc2lvbj1UcnVlLHByZWV4ZWNfZm49Ym91bmQpCiAgdGltZWRfb3V0PUZhbHNlCiAgdHJ5OnAud2FpdCh0aW1lb3V0PXRpbWVvdXQpCiAgZXhjZXB0IHN1YnByb2Nlc3MuVGltZW91dEV4cGlyZWQ6CiAgIG9zLmtpbGxwZyhwLnBpZCxzaWduYWwuU0lHS0lMTCk7cC53YWl0KCk7dGltZWRfb3V0PVRydWUKIGV2ZW50PXsnbGFiZWwnOmxhYmVsLCdhcmd2JzphcmdzLCdleGl0X2NvZGUnOnAucmV0dXJuY29kZSwnc2Vjb25kcyc6dGltZS5tb25vdG9uaWMoKS1zdGFydGVkLCdzdGRvdXQnOm91dC5uYW1lLCdzdGRlcnInOmVyci5uYW1lLCdzdGRvdXRfYnl0ZXMnOm91dC5zdGF0KCkuc3Rfc2l6ZSwnc3RkZXJyX2J5dGVzJzplcnIuc3RhdCgpLnN0X3NpemUsJ3N0ZG91dF9zaGEyNTYnOnNoYShvdXQpLCdzdGRlcnJfc2hhMjU2JzpzaGEoZXJyKX0KIGV2ZW50Wyd0aW1lZF9vdXQnXT10aW1lZF9vdXQ7cmVjZWlwdFsnY29tbWFuZHMnXS5hcHBlbmQoZXZlbnQpO3dyaXRlaignYnVpbGQtcHJvZ3Jlc3MtJytsYWJlbCsnLmpzb24nLHJlY2VpcHQpCiBpZiB0aW1lZF9vdXQ6cmFpc2UgUnVudGltZUVycm9yKGxhYmVsKydfVElNRU9VVCcpCiBpZiBwLnJldHVybmNvZGU6cmFpc2UgUnVudGltZUVycm9yKGxhYmVsKydfRVhJVF8nK3N0cihwLnJldHVybmNvZGUpKQogcmV0dXJuIG91dC5yZWFkX3RleHQoKQp0cnk6CiBwYXlsb2FkPXN5cy5zdGRpbi5idWZmZXIucmVhZCgyMCoxMDI0KjEwMjQrMSkKIGlmIGxlbihwYXlsb2FkKT4yMCoxMDI0KjEwMjQ6cmFpc2UgUnVudGltZUVycm9yKCdJTlBVVF9UT09fTEFSR0UnKQogZGF0YT1qc29uLmxvYWRzKHBheWxvYWQpO2Jsb2I9YmFzZTY0LmI2NGRlY29kZShkYXRhWydhcmNoaXZlJ10sdmFsaWRhdGU9VHJ1ZSk7b2I9YmFzZTY0LmI2NGRlY29kZShkYXRhWydvcmFjbGUnXSx2YWxpZGF0ZT1UcnVlKQogaWYgaGFzaGxpYi5zaGEyNTYoYmxvYikuaGV4ZGlnZXN0KCkhPUVYUEVDVEVEIG9yIGhhc2hsaWIuc2hhMjU2KG9iKS5oZXhkaWdlc3QoKSE9T1JBQ0xFOnJhaXNlIFJ1bnRpbWVFcnJvcignSU5QVVRfSEFTSF9NSVNNQVRDSCcpCiBwYWNrZXQ9anNvbi5sb2Fkcyh6bGliLmRlY29tcHJlc3MoYmxvYikpO29yYWNsZT1qc29uLmxvYWRzKG9iKQogaWYgbGVuKHBhY2tldFsnZmlsZXMnXSkhPTc1MiBvciBsZW4ob3JhY2xlWydmaW5hbF9zb3VyY2Vfc2hhMjU2J10pIT03NTIgb3IgbGVuKG9yYWNsZVsncHJvdmVuYW5jZSddWydmb3JtYXRfcGF0aHMnXSkhPTEwODpyYWlzZSBSdW50aW1lRXJyb3IoJ1NPVVJDRV9DT1VOVFNfTUlTTUFUQ0gnKQogc291cmNlPXJvb3QvJ3NvdXJjZSc7c291cmNlLm1rZGlyKG1vZGU9MG83MDApCiBmb3IgcmVsLGI2NCBpbiBwYWNrZXRbJ2ZpbGVzJ10uaXRlbXMoKToKICB0YXJnZXQ9KHNvdXJjZS9yZWwpLnJlc29sdmUoKQogIGlmIG5vdCB0YXJnZXQuaXNfcmVsYXRpdmVfdG8oc291cmNlKSBvciB0YXJnZXQ9PXNvdXJjZTpyYWlzZSBSdW50aW1lRXJyb3IoJ1VOU0FGRV9TT1VSQ0VfUEFUSCcpCiAgdmFsdWU9YmFzZTY0LmI2NGRlY29kZShiNjQsdmFsaWRhdGU9VHJ1ZSkKICBpZiBoYXNobGliLnNoYTI1Nih2YWx1ZSkuaGV4ZGlnZXN0KCkhPXBhY2tldFsnc2hhMjU2J11bcmVsXTpyYWlzZSBSdW50aW1lRXJyb3IoJ1NPVVJDRV9IQVNIX01JU01BVENIJykKICB0YXJnZXQucGFyZW50Lm1rZGlyKHBhcmVudHM9VHJ1ZSxleGlzdF9vaz1UcnVlKTt0YXJnZXQud3JpdGVfYnl0ZXModmFsdWUpCiBnbz1QYXRoLmhvbWUoKS8nLmNhY2hlL2NvZGV4LWdvLTEuMjYuMy9nby9iaW4vZ28nO2dvZm10PWdvLnBhcmVudC8nZ29mbXQnCiBpZiBub3QgZ28uaXNfZmlsZSgpIG9yIG5vdCBnb2ZtdC5pc19maWxlKCk6cmFpc2UgUnVudGltZUVycm9yKCdDQUNIRURfR09fMV8yNl8zX1VOQVZBSUxBQkxFX05PX0lOU1RBTEwnKQogaWYgc2hhKGdvKSE9b3JhY2xlWydwcm92ZW5hbmNlJ11bJ2dvX2JpbmFyeV9zaGEyNTYnXSBvciBzaGEoZ29mbXQpIT1vcmFjbGVbJ3Byb3ZlbmFuY2UnXVsnZ29mbXRfYmluYXJ5X3NoYTI1NiddOnJhaXNlIFJ1bnRpbWVFcnJvcignVE9PTENIQUlOX09SQUNMRV9IQVNIX01JU01BVENIJykKIGVudj1kaWN0KG9zLmVudmlyb24sR09NQVhQUk9DUz0nMicsR09GTEFHUz0nLXA9MicsR09UT09MQ0hBSU49J2xvY2FsJyxHT1BST1hZPSdvZmYnLEdPU1VNREI9J29mZicsUEFUSD1zdHIoZ28ucGFyZW50KSsnOicrb3MuZW52aXJvbi5nZXQoJ1BBVEgnLCcvdXNyL2JpbjovYmluJykpCiByZWNlaXB0WydlbnZpcm9ubWVudCddPXtrOmVudltrXSBmb3IgayBpbiAoJ0dPTUFYUFJPQ1MnLCdHT0ZMQUdTJywnR09UT09MQ0hBSU4nLCdHT1BST1hZJywnR09TVU1EQicpfTtyZWNlaXB0WydhZmZpbml0eV9jcHVzJ109c29ydGVkKG9zLnNjaGVkX2dldGFmZmluaXR5KDApKVs6Ml0KIHJlY2VpcHRbJ2dvX3ZlcnNpb24nXT1jb21tYW5kKCdnby12ZXJzaW9uJyxbc3RyKGdvKSwndmVyc2lvbiddLHNvdXJjZSwxNSkuc3RyaXAoKTtyZWNlaXB0Wydnb19zaGEyNTYnXT1zaGEoZ28pO3JlY2VpcHRbJ2dvZm10X3NoYTI1NiddPXNoYShnb2ZtdCkKIGlmIHJlY2VpcHRbJ2dvX3ZlcnNpb24nXSE9J2dvIHZlcnNpb24gZ28xLjI2LjMgbGludXgvYW1kNjQnOnJhaXNlIFJ1bnRpbWVFcnJvcignR09fVkVSU0lPTl9NSVNNQVRDSCcpCiBjb21tYW5kKCdnb2ZtdCcsW3N0cihnb2ZtdCksJy13J10rb3JhY2xlWydwcm92ZW5hbmNlJ11bJ2Zvcm1hdF9wYXRocyddLHNvdXJjZSw0NSkKIGZvcm1hdHRlZD17cmVsOnNoYShzb3VyY2UvcmVsKSBmb3IgcmVsIGluIHBhY2tldFsnZmlsZXMnXX0KIGlmIGZvcm1hdHRlZCE9b3JhY2xlWydmaW5hbF9zb3VyY2Vfc2hhMjU2J106cmFpc2UgUnVudGltZUVycm9yKCdGT1JNQVRURURfU09VUkNFX09SQUNMRV9NSVNNQVRDSCcpCiByZWNlaXB0Wydzb3VyY2VfY291bnQnXT1sZW4oZm9ybWF0dGVkKTtyZWNlaXB0Wydmb3JtYXRfcGF0aF9jb3VudCddPTEwODtyZWNlaXB0Wydmb3JtYXR0ZWRfc291cmNlX3NoYTI1NiddPWZvcm1hdHRlZDtyZWNlaXB0WydvcmFjbGVfc2hhMjU2J109T1JBQ0xFCiAoc291cmNlLydiaW4nKS5ta2Rpcihtb2RlPTBvNzAwKQogY29tbWFuZCgnbmV4dXMtYnVpbGQnLFtzdHIoZ28pLCdidWlsZCcsJy10cmltcGF0aCcsJy1idWlsZHZjcz1mYWxzZScsJy1vJyxzdHIoc291cmNlLydiaW4vbmV4dXMnKSwnLi9jbWQvc2VydmVyJ10sc291cmNlLyduZXh1cycsNDgwKQogY29tbWFuZCgnc2VudHJ5LWJ1aWxkJyxbc3RyKGdvKSwnYnVpbGQnLCctdHJpbXBhdGgnLCctYnVpbGR2Y3M9ZmFsc2UnLCctbycsc3RyKHNvdXJjZS8nYmluL3NlbnRyeScpLCcuL2NtZC9hZ2VudCddLHNvdXJjZS8nc2VudHJ5Jyw0ODApCiBpZiB7cmVsOnNoYShzb3VyY2UvcmVsKSBmb3IgcmVsIGluIHBhY2tldFsnZmlsZXMnXX0hPWZvcm1hdHRlZDpyYWlzZSBSdW50aW1lRXJyb3IoJ0JVSUxEX0NIQU5HRURfU09VUkNFJykKIGNvbW1hbmQoJ3ByZXBhcmUtbWFuaWZlc3QnLFtzeXMuZXhlY3V0YWJsZSxzdHIoc291cmNlLydzY3JpcHRzL3JlYWxpdHkvcHJlcGFyZV9pbmZyYV9tYW5pZmVzdC5weScpLFJVTisnLXNvdXJjZTA1LScrRVhQRUNURURdLHNvdXJjZSwzMCkKIG1hbmlmZXN0PWpzb24ubG9hZHMoKHNvdXJjZS8naW5mcmEtYnVpbGQuanNvbicpLnJlYWRfdGV4dCgpKQogaWYgYW55KGZvcm1hdHRlZC5nZXQocmVsKSE9ZGlnZXN0IGZvciByZWwsZGlnZXN0IGluIG1hbmlmZXN0Wydzb3VyY2VfZmlsZXMnXS5pdGVtcygpKTpyYWlzZSBSdW50aW1lRXJyb3IoJ01BTklGRVNUX09SQUNMRV9NSVNNQVRDSCcpCiByZWNlaXB0WydiaW5hcmllcyddPXtuYW1lOnsnc2hhMjU2JzpzaGEoc291cmNlLydiaW4nL25hbWUpLCdieXRlcyc6KHNvdXJjZS8nYmluJy9uYW1lKS5zdGF0KCkuc3Rfc2l6ZX0gZm9yIG5hbWUgaW4gKCduZXh1cycsJ3NlbnRyeScpfQogcmVjZWlwdFsnbWFuaWZlc3Rfc2hhMjU2J109c2hhKHNvdXJjZS8naW5mcmEtYnVpbGQuanNvbicpO3JlY2VpcHRbJ3N0YXR1cyddPSdCVUlMRF9QQVNTX1NPVVJDRV9CT1VORCc7cmVjZWlwdFsnZmluaXNoZWRfdW5peCddPXRpbWUudGltZSgpO3dyaXRlaignYnVpbGQtcmVjZWlwdC5qc29uJyxyZWNlaXB0KQogYnVuZGxlPXJvb3QvJ2NvbXBpbGVkLWJ1bmRsZS50YXIuZ3onCiB3aXRoIHRhcmZpbGUub3BlbihidW5kbGUsJ3c6Z3onLGNvbXByZXNzbGV2ZWw9MSkgYXMgYXJjaGl2ZToKICBhcmNoaXZlLmFkZChzb3VyY2UsYXJjbmFtZT0nc291cmNlJyxyZWN1cnNpdmU9VHJ1ZSkKICBhcmNoaXZlLmFkZChyb290LydidWlsZC1yZWNlaXB0Lmpzb24nLGFyY25hbWU9J2J1aWxkLXJlY2VpcHQuanNvbicpCiAgZm9yIGxvZyBpbiByb290Lmdsb2IoJyoubG9nJyk6YXJjaGl2ZS5hZGQobG9nLGFyY25hbWU9J2xvZ3MvJytsb2cubmFtZSkKIGV4cG9ydD17J3NjaGVtYSc6MSwnc3RhdHVzJzpyZWNlaXB0WydzdGF0dXMnXSwncnVuX2lkJzpSVU4sJ3Jvb3QnOnN0cihyb290KSwnbm9kZSc6cmVjZWlwdFsnbm9kZSddLCdidW5kbGUnOnN0cihidW5kbGUpLCdidW5kbGVfYnl0ZXMnOmJ1bmRsZS5zdGF0KCkuc3Rfc2l6ZSwnYnVuZGxlX3NoYTI1Nic6c2hhKGJ1bmRsZSksJ3JlY2VpcHRfc2hhMjU2JzpzaGEocm9vdC8nYnVpbGQtcmVjZWlwdC5qc29uJyksJ2FyY2hpdmVfc2hhMjU2JzpFWFBFQ1RFRCwnYmluYXJpZXMnOnJlY2VpcHRbJ2JpbmFyaWVzJ119CiB3cml0ZWooJ2V4cG9ydC1yZWNlaXB0Lmpzb24nLGV4cG9ydCk7cHJpbnQoanNvbi5kdW1wcyhleHBvcnQpLGZsdXNoPVRydWUpCmV4Y2VwdCBFeGNlcHRpb24gYXMgZXJyb3I6CiByZWNlaXB0WydzdGF0dXMnXT0nQlVJTERfQkxPQ0tFRF9PUl9GQUlMRUQnO3JlY2VpcHRbJ2V4Y2VwdGlvbl90eXBlJ109dHlwZShlcnJvcikuX19uYW1lX187cmVjZWlwdFsnZXJyb3InXT1zdHIoZXJyb3IpWzoyNDBdO3JlY2VpcHRbJ2ZpbmlzaGVkX3VuaXgnXT10aW1lLnRpbWUoKTt3cml0ZWooJ2J1aWxkLXJlY2VpcHQuanNvbicscmVjZWlwdCkKIHByaW50KGpzb24uZHVtcHMoeydzY2hlbWEnOjEsJ3J1bl9pZCc6UlVOLCdzdGF0dXMnOnJlY2VpcHRbJ3N0YXR1cyddLCdub2RlJzpyZWNlaXB0Wydub2RlJ10sJ3Jvb3QnOnN0cihyb290KSwncmVjZWlwdF9zaGEyNTYnOnNoYShyb290LydidWlsZC1yZWNlaXB0Lmpzb24nKSwnZXJyb3InOnJlY2VpcHRbJ2Vycm9yJ10sJ2NvbW1hbmRzJzpyZWNlaXB0Wydjb21tYW5kcyddfSksZmx1c2g9VHJ1ZSkK'
ROOT=Path.cwd();result={'schema':1,'run_id':RUN,'status':'STARTED','actual_head':platform.node(),'archive_sha256':ARCHIVE,'started_unix':time.time(),'steps':[],'application_launch_authorized':True,'application_probe_started':False,'policy_changes':False,'installs':False};staging=None;staging_id=None;peer_root=None;target=None

def sha(p):
 h=hashlib.sha256()
 with p.open('rb') as f:
  for block in iter(lambda:f.read(1048576),b''):h.update(block)
 return h.hexdigest()
def writej(name,value):
 with (ROOT/name).open('x') as f:json.dump(value,f,indent=2,sort_keys=True);f.write(chr(10))
def progress(name,value):
 writej(RUN+'-'+name+'.json',value);print(json.dumps({'run_id':RUN,'step':name,**value}),flush=True)
def transport(label,args,input=None,timeout=30):
 start=time.monotonic();p=subprocess.run(args,input=input,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=timeout)
 step={'label':label,'exit_code':p.returncode,'seconds':time.monotonic()-start,'stdout_bytes':len(p.stdout),'stderr_bytes':len(p.stderr),'stdout_sha256':hashlib.sha256(p.stdout).hexdigest(),'stderr_sha256':hashlib.sha256(p.stderr).hexdigest()};result['steps'].append(step)
 with (ROOT/(RUN+'-'+label+'.stdout')).open('xb') as f:f.write(p.stdout)
 with (ROOT/(RUN+'-'+label+'.stderr')).open('xb') as f:f.write(p.stderr)
 if p.returncode:raise RuntimeError(label+'_EXIT_'+str(p.returncode))
 return p.stdout
try:
 if platform.system()!='Linux' or os.geteuid()!=0:raise RuntimeError('AUTHORIZED_ROOT_HEAD_PARENT_REQUIRED')
 blob=(ROOT/'source-packet.json.z').read_bytes();ob=(ROOT/'format-oracle-05.json').read_bytes()
 if hashlib.sha256(blob).hexdigest()!=ARCHIVE or hashlib.sha256(ob).hexdigest()!=ORACLE:raise RuntimeError('IMMUTABLE_INPUT_HASH_MISMATCH')
 from distribute_snapshot import registered_targets
 targets=registered_targets();target=next((x for x in targets if x['name']=='node-12'),None)
 if target is None:raise RuntimeError('REGISTERED_NODE12_NOT_AVAILABLE')
 result['registered_build_target']=target['name'];result['registry_host_sha256']=hashlib.sha256(target['host'].encode()).hexdigest()
 ssh=['ssh','-T','-p','2222','-o','BatchMode=yes','-o','StrictHostKeyChecking=yes','-o','ConnectTimeout=8','ms-terminal@'+target['host']]
 code=base64.b64decode(PEER_B64).decode('utf-8')
 cmd='python3 -c '+shlex.quote(code)
 progress('build-start',{'target':target['name'],'GOMAXPROCS':'2','GOFLAGS':'-p=2','downloads':False,'archive_sha256':ARCHIVE})
 output=transport('peer-build',ssh+[cmd],json.dumps({'archive':base64.b64encode(blob).decode(),'oracle':base64.b64encode(ob).decode()}).encode(),timeout=1040)
 export=json.loads(output);result['build_export']=export;peer_root=export.get('root');writej(RUN+'-export-receipt.json',export)
 if not isinstance(peer_root,str) or not re.fullmatch('/tmp/'+RUN+r'-[A-Za-z0-9_-]+',peer_root):raise RuntimeError('UNSAFE_PEER_BUILD_ROOT')
 if export.get('status')!='BUILD_PASS_SOURCE_BOUND':
  retrieve="import pathlib,sys,base64,json; p=pathlib.Path("+repr(peer_root)+"); files=[p/'build-receipt.json']+sorted(p.glob('*.log')); assert all(f.is_file() and not f.is_symlink() for f in files) and sum(f.stat().st_size for f in files)<=64*1024*1024; print(json.dumps({f.name:base64.b64encode(f.read_bytes()).decode() for f in files}))"
  failed=json.loads(transport('failed-build-artifacts',ssh+['python3 -c '+shlex.quote(retrieve)],timeout=45))
  receipt_bytes=base64.b64decode(failed['build-receipt.json'],validate=True)
  if hashlib.sha256(receipt_bytes).hexdigest()!=export['receipt_sha256']:raise RuntimeError('FAILED_BUILD_RECEIPT_HASH_MISMATCH')
  for name,value in failed.items():
   if name!='build-receipt.json' and not re.fullmatch('[a-z-]+[.](stdout|stderr)[.]log',name):raise RuntimeError('UNSAFE_FAILURE_LOG_NAME')
   with (ROOT/(RUN+'-failed-'+name)).open('xb') as f:f.write(base64.b64decode(value,validate=True))
  raise RuntimeError('PEER_BUILD_DID_NOT_PASS')
 bundle=ROOT/(RUN+'-compiled-bundle.tar.gz')
 if bundle.exists():raise RuntimeError('BUNDLE_OUTPUT_EXISTS')
 scp=['scp','-P','2222','-o','BatchMode=yes','-o','StrictHostKeyChecking=yes','-o','ConnectTimeout=8','ms-terminal@'+target['host']+':'+export['bundle'],str(bundle)]
 transport('bundle-scp',scp,timeout=180)
 if bundle.stat().st_size!=export['bundle_bytes'] or sha(bundle)!=export['bundle_sha256']:raise RuntimeError('COMPILED_BUNDLE_COPY_HASH_MISMATCH')
 result['copied_bundle_sha256']=sha(bundle);progress('bundle-verified',{'target':target['name'],'bytes':bundle.stat().st_size,'sha256':sha(bundle),'binaries':export['binaries']})
 account=pwd.getpwnam('nobody')
 if account.pw_uid<=0 or account.pw_gid<=0:raise RuntimeError('EXISTING_NONPRIVILEGED_ACCOUNT_REQUIRED')
 staging=Path(tempfile.mkdtemp(prefix=RUN+'-head-',dir='/tmp'));os.chmod(staging,0o700);s=staging.lstat();staging_id=(s.st_dev,s.st_ino)
 with tarfile.open(bundle,'r:gz') as archive:
  members=archive.getmembers()
  if len(members)>2500:raise RuntimeError('BUNDLE_ENTRY_BOUND')
  for member in members:
   destination=(staging/member.name).resolve()
   if not destination.is_relative_to(staging) or destination==staging or not (member.isdir() or member.isfile()):raise RuntimeError('UNSAFE_BUNDLE_MEMBER')
  archive.extractall(staging,members=members,filter='data')
 source=staging/'source';oracle=json.loads(ob)
 if sha(staging/'build-receipt.json')!=export['receipt_sha256']:raise RuntimeError('HEAD_BUILD_RECEIPT_HASH_MISMATCH')
 build_receipt=json.loads((staging/'build-receipt.json').read_text())
 if sha(source/'infra-build.json')!=build_receipt['manifest_sha256']:raise RuntimeError('HEAD_MANIFEST_HASH_MISMATCH')
 for rel,digest in oracle['final_source_sha256'].items():
  path=source/rel
  if not path.is_file() or path.is_symlink() or sha(path)!=digest:raise RuntimeError('HEAD_SOURCE_ORACLE_MISMATCH')
 for name,info in export['binaries'].items():
  path=source/'bin'/name
  if path.stat().st_size!=info['bytes'] or sha(path)!=info['sha256']:raise RuntimeError('HEAD_BINARY_HASH_MISMATCH')
 manifest=json.loads((source/'infra-build.json').read_text())
 if any(oracle['final_source_sha256'].get(rel)!=digest for rel,digest in manifest['source_files'].items()):raise RuntimeError('HEAD_MANIFEST_SOURCE_MISMATCH')
 for name in ('nexus','sentry'):
  if manifest['binaries'][name]['sha256']!=export['binaries'][name]['sha256']:raise RuntimeError('HEAD_MANIFEST_BINARY_MISMATCH')
 for item in sorted(staging.rglob('*'),key=lambda p:len(p.parts),reverse=True):
  if item.is_symlink():raise RuntimeError('UNEXPECTED_STAGE_LINK')
  os.chown(item,account.pw_uid,account.pw_gid);os.chmod(item,0o700 if item.is_dir() else 0o500 if item.parent==source/'bin' else 0o400)
 os.chown(staging,account.pw_uid,account.pw_gid);os.chmod(staging,0o700)
 evidence=staging/'infrastructure-evidence.json';probe=source/'scripts/reality/infrastructure_probe.py'
 if sha(Path('/usr/bin/bwrap'))!='523da3e7399044be5163aee6f57a77a6bef7454376e28f0a0627920bae1b76b6':raise RuntimeError('HEAD_BWRAP_PREVIOUSLY_OBSERVED_HASH_MISMATCH')
 if sha(probe)!='8c08761b8a037799567ef1b5f76b49641ca939c5557e53a36afec9f31046efc8':raise RuntimeError('FROZEN_PROBE_HASH_MISMATCH')
 def drop():
  os.umask(0o077);os.setgroups([]);os.setresgid(account.pw_gid,account.pw_gid,account.pw_gid);os.setresuid(account.pw_uid,account.pw_uid,account.pw_uid)
  status=Path('/proc/self/status').read_text();fields=dict((line.split(':',1)[0],line.split(':',1)[1].strip()) for line in status.splitlines() if ':' in line)
  if os.getuid()!=account.pw_uid or os.geteuid()!=account.pw_uid or os.getgroups() or int(fields['CapEff'],16) or int(fields['CapPrm'],16):raise RuntimeError('NONPRIVILEGED_EXECUTION_REQUIRED')
 environment={'PATH':'/usr/local/bin:/usr/bin:/bin','HOME':str(staging),'TMPDIR':str(staging),'LC_ALL':'C','PYTHONDONTWRITEBYTECODE':'1','GOMAXPROCS':'2'}
 argv=[str(Path(sys.executable).resolve()),'-I',str(probe),'--nexus',str(source/'bin/nexus'),'--sentry',str(source/'bin/sentry'),'--manifest',str(source/'infra-build.json'),'--source-root',str(source),'--output',str(evidence),'--bwrap','/usr/bin/bwrap','--deadline','180']
 result['application_probe_started']=True;result['unprivileged_identity']={'name':'nobody','uid':account.pw_uid,'gid':account.pw_gid,'supplementary_groups':[],'CapEff':0,'CapPrm':0};result['probe_helper_sha256']=sha(probe);result['bwrap_sha256']=sha(Path('/usr/bin/bwrap'))
 progress('probe-start',{'actual_head':platform.node(),'uid':account.pw_uid,'gid':account.pw_gid,'helper_sha256':sha(probe),'bwrap_sha256':result['bwrap_sha256']})
 started=time.monotonic();proc=subprocess.Popen(argv,cwd=str(staging),env=environment,stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.PIPE,preexec_fn=drop,start_new_session=True)
 try:stdout,stderr=proc.communicate(timeout=210)
 except subprocess.TimeoutExpired:
  os.killpg(proc.pid,signal.SIGKILL);stdout,stderr=proc.communicate(timeout=3);result['probe_wrapper_timeout']=True
 for label,value in [('probe-stdout',stdout),('probe-stderr',stderr)]:
  with (ROOT/(RUN+'-'+label+'.log')).open('xb') as f:f.write(value)
 result['probe_exit_code']=proc.returncode;result['probe_seconds']=time.monotonic()-started;result['probe_parent_reaped']=proc.poll() is not None
 if evidence.is_file():
  eb=evidence.read_bytes()
  with (ROOT/(RUN+'-evidence.json')).open('xb') as f:f.write(eb)
  ev=json.loads(eb);result['probe_status']=ev.get('status');result['probe_evidence_sha256']=hashlib.sha256(eb).hexdigest();result['checks']={k:v.get('status') for k,v in ev.get('checks',{}).items()};result['status']='PROBE_'+str(ev.get('status'))
 else:raise RuntimeError('NO_PROBE_EVIDENCE')
 for name in ('build-receipt.json',):
  shutil.copyfile(staging/name,ROOT/(RUN+'-'+name))
 shutil.copyfile(source/'infra-build.json',ROOT/(RUN+'-infra-build.json'))
 for log in (staging/'logs').glob('*.log'):shutil.copyfile(log,ROOT/(RUN+'-build-'+log.name))
 progress('probe-finished',{'status':result['status'],'exit_code':proc.returncode,'checks':result.get('checks',{})})
except Exception as error:
 result.update(status='BLOCKED_OR_FAILED',exception_type=type(error).__name__,error=str(error)[:500]);progress('blocked',{'error_type':type(error).__name__,'error':result['error']})
finally:
 if staging is not None:
  try:
   cur=staging.lstat()
   if staging.parent!=Path('/tmp') or not staging.name.startswith(RUN+'-head-') or not stat.S_ISDIR(cur.st_mode) or (cur.st_dev,cur.st_ino)!=staging_id or not shutil.rmtree.avoids_symlink_attacks:raise RuntimeError('HEAD_STAGING_CLEANUP_IDENTITY_MISMATCH')
   shutil.rmtree(staging);result['head_temporary_state_removed']=not staging.exists()
  except Exception as error:result['head_cleanup_error']=type(error).__name__;result['head_temporary_state_removed']=False
 if peer_root is not None and target is not None and re.fullmatch('/tmp/'+RUN+r'-[A-Za-z0-9_-]+',peer_root):
  try:
   cleanup="import pathlib,shutil; p=pathlib.Path("+repr(peer_root)+"); assert p.parent==pathlib.Path('/tmp') and p.name.startswith("+repr(RUN+'-')+") and p.is_dir() and not p.is_symlink() and shutil.rmtree.avoids_symlink_attacks; shutil.rmtree(p); print('PEER_TEMP_REMOVED',not p.exists())"
   clean=transport('peer-cleanup',ssh+['python3 -c '+shlex.quote(cleanup)],timeout=20);result['peer_temporary_state_removed']=b'PEER_TEMP_REMOVED True' in clean
  except Exception as error:result['peer_cleanup_error']=type(error).__name__;result['peer_temporary_state_removed']=False
 result['finished_unix']=time.time();writej(RUN+'-result.json',result)
 print(json.dumps({'run_id':RUN,'status':result['status'],'head':result['actual_head'],'probe_status':result.get('probe_status'),'error':result.get('error'),'head_cleanup':result.get('head_temporary_state_removed'),'peer_cleanup':result.get('peer_temporary_state_removed')}),flush=True)
