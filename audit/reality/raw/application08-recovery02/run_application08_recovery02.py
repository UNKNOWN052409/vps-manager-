#!/usr/bin/env python3
"""Closed source08 build on one registered peer; private infrastructure07, held for master release."""
import base64,hashlib,json,os,platform,pwd,re,selectors,shlex,shutil,signal,stat,subprocess,sys,tarfile,tempfile,time
from pathlib import Path
RUN="application08-recovery02-20261208-79e85ff1"
ARCHIVE=None
ORACLE=None
PEER_TEMPLATE_B64="aW1wb3J0IGJhc2U2NCxoYXNobGliLGpzb24sb3MscGF0aGxpYixwbGF0Zm9ybSxyZXNvdXJjZSxzaHV0aWwsc2lnbmFsLHN1YnByb2Nlc3Msc3lzLHRhcmZpbGUsdGVtcGZpbGUsdGltZSx6bGliCmZyb20gcGF0aGxpYiBpbXBvcnQgUGF0aApSVU49X19SVU5fXwpFWFBFQ1RFRD1fX0FSQ0hJVkVfXwpPUkFDTEU9X19PUkFDTEVfXwpyb290PVBhdGgodGVtcGZpbGUubWtkdGVtcChwcmVmaXg9UlVOKyctJyxkaXI9Jy90bXAnKSk7b3MuY2htb2Qocm9vdCwwbzcwMCkKcmVjZWlwdD17J3NjaGVtYSc6MSwncnVuX2lkJzpSVU4sJ3N0YXR1cyc6J0JMT0NLRUQnLCdub2RlJzpwbGF0Zm9ybS5ub2RlKCksJ3N0YXJ0ZWRfdW5peCc6dGltZS50aW1lKCksJ2FyY2hpdmVfc2hhMjU2JzpFWFBFQ1RFRCwnY29tbWFuZHMnOltdLCdyb290JzpzdHIocm9vdCksJ2FwcGxpY2F0aW9uX2xhdW5jaGVzJzowLCdkb3dubG9hZHMnOkZhbHNlLCdpbnN0YWxscyc6RmFsc2V9CmRlZiBzaGEocCk6CiBoPWhhc2hsaWIuc2hhMjU2KCkKIHdpdGggcC5vcGVuKCdyYicpIGFzIGY6CiAgZm9yIGJsb2NrIGluIGl0ZXIobGFtYmRhOmYucmVhZCgxMDQ4NTc2KSxiJycpOmgudXBkYXRlKGJsb2NrKQogcmV0dXJuIGguaGV4ZGlnZXN0KCkKZGVmIHdyaXRlaihuYW1lLHZhbHVlKToKIHdpdGggKHJvb3QvbmFtZSkub3BlbigneCcpIGFzIGY6anNvbi5kdW1wKHZhbHVlLGYsaW5kZW50PTIsc29ydF9rZXlzPVRydWUpO2Yud3JpdGUoY2hyKDEwKSkKZGVmIGNvbW1hbmQobGFiZWwsYXJncyxjd2QsdGltZW91dD00ODApOgogc3RhcnRlZD10aW1lLm1vbm90b25pYygpO291dD1yb290LyhsYWJlbCsnLnN0ZG91dC5sb2cnKTtlcnI9cm9vdC8obGFiZWwrJy5zdGRlcnIubG9nJykKIGRlZiBib3VuZCgpOgogIG9zLnVtYXNrKDBvMDc3KQogIGlmIGxlbihvcy5zY2hlZF9nZXRhZmZpbml0eSgwKSk+Mjpvcy5zY2hlZF9zZXRhZmZpbml0eSgwLHNldChzb3J0ZWQob3Muc2NoZWRfZ2V0YWZmaW5pdHkoMCkpWzoyXSkpCiAgcmVzb3VyY2Uuc2V0cmxpbWl0KHJlc291cmNlLlJMSU1JVF9GU0laRSwoMTYqMTAyNCoxMDI0LDE2KjEwMjQqMTAyNCkpIGlmIGxhYmVsPT0nZ29mbXQnIGVsc2UgTm9uZQogd2l0aCBvdXQub3BlbigneGInKSBhcyBzdGRvdXQsZXJyLm9wZW4oJ3hiJykgYXMgc3RkZXJyOgogIHA9c3VicHJvY2Vzcy5Qb3BlbihhcmdzLGN3ZD1zdHIoY3dkKSxzdGRpbj1zdWJwcm9jZXNzLkRFVk5VTEwsc3Rkb3V0PXN0ZG91dCxzdGRlcnI9c3RkZXJyLGVudj1lbnYsc3RhcnRfbmV3X3Nlc3Npb249VHJ1ZSxwcmVleGVjX2ZuPWJvdW5kKQogIHRpbWVkX291dD1GYWxzZQogIHRyeTpwLndhaXQodGltZW91dD10aW1lb3V0KQogIGV4Y2VwdCBzdWJwcm9jZXNzLlRpbWVvdXRFeHBpcmVkOgogICBvcy5raWxscGcocC5waWQsc2lnbmFsLlNJR0tJTEwpO3Aud2FpdCgpO3RpbWVkX291dD1UcnVlCiBldmVudD17J2xhYmVsJzpsYWJlbCwnYXJndic6YXJncywnZXhpdF9jb2RlJzpwLnJldHVybmNvZGUsJ3NlY29uZHMnOnRpbWUubW9ub3RvbmljKCktc3RhcnRlZCwnc3Rkb3V0JzpvdXQubmFtZSwnc3RkZXJyJzplcnIubmFtZSwnc3Rkb3V0X2J5dGVzJzpvdXQuc3RhdCgpLnN0X3NpemUsJ3N0ZGVycl9ieXRlcyc6ZXJyLnN0YXQoKS5zdF9zaXplLCdzdGRvdXRfc2hhMjU2JzpzaGEob3V0KSwnc3RkZXJyX3NoYTI1Nic6c2hhKGVycil9CiBldmVudFsndGltZWRfb3V0J109dGltZWRfb3V0O3JlY2VpcHRbJ2NvbW1hbmRzJ10uYXBwZW5kKGV2ZW50KTt3cml0ZWooJ2J1aWxkLXByb2dyZXNzLScrbGFiZWwrJy5qc29uJyxyZWNlaXB0KQogaWYgdGltZWRfb3V0OnJhaXNlIFJ1bnRpbWVFcnJvcihsYWJlbCsnX1RJTUVPVVQnKQogaWYgcC5yZXR1cm5jb2RlOnJhaXNlIFJ1bnRpbWVFcnJvcihsYWJlbCsnX0VYSVRfJytzdHIocC5yZXR1cm5jb2RlKSkKIHJldHVybiBvdXQucmVhZF90ZXh0KCkKdHJ5OgogcGF5bG9hZD1zeXMuc3RkaW4uYnVmZmVyLnJlYWQoMjAqMTAyNCoxMDI0KzEpCiBpZiBsZW4ocGF5bG9hZCk+MjAqMTAyNCoxMDI0OnJhaXNlIFJ1bnRpbWVFcnJvcignSU5QVVRfVE9PX0xBUkdFJykKIGRhdGE9anNvbi5sb2FkcyhwYXlsb2FkKTtibG9iPWJhc2U2NC5iNjRkZWNvZGUoZGF0YVsnYXJjaGl2ZSddLHZhbGlkYXRlPVRydWUpO29iPWJhc2U2NC5iNjRkZWNvZGUoZGF0YVsnb3JhY2xlJ10sdmFsaWRhdGU9VHJ1ZSkKIGlmIG9zLmdldHVpZCgpPT0wIG9yIHBsYXRmb3JtLnN5c3RlbSgpIT0nTGludXgnOnJhaXNlIFJ1bnRpbWVFcnJvcignUkVHSVNURVJFRF9VTlBSSVZJTEVHRURfTElOVVhfUEVFUl9SRVFVSVJFRCcpCiBpZiBoYXNobGliLnNoYTI1NihibG9iKS5oZXhkaWdlc3QoKSE9RVhQRUNURUQgb3IgaGFzaGxpYi5zaGEyNTYob2IpLmhleGRpZ2VzdCgpIT1PUkFDTEU6cmFpc2UgUnVudGltZUVycm9yKCdJTlBVVF9IQVNIX01JU01BVENIJykKIHBhY2tldD1qc29uLmxvYWRzKHpsaWIuZGVjb21wcmVzcyhibG9iKSk7b3JhY2xlPWpzb24ubG9hZHMob2IpCiBpZiBub3QgcGFja2V0WydmaWxlcyddIG9yIGxlbihwYWNrZXRbJ2ZpbGVzJ10pIT1sZW4ob3JhY2xlWydmaW5hbF9zb3VyY2Vfc2hhMjU2J10pIG9yIHNldChwYWNrZXRbJ2ZpbGVzJ10pIT1zZXQob3JhY2xlWydmaW5hbF9zb3VyY2Vfc2hhMjU2J10pOnJhaXNlIFJ1bnRpbWVFcnJvcignU09VUkNFX0NPVU5UU19NSVNNQVRDSCcpCiBzb3VyY2U9cm9vdC8nc291cmNlJztzb3VyY2UubWtkaXIobW9kZT0wbzcwMCkKIGZvciByZWwsYjY0IGluIHBhY2tldFsnZmlsZXMnXS5pdGVtcygpOgogIHRhcmdldD0oc291cmNlL3JlbCkucmVzb2x2ZSgpCiAgaWYgbm90IHRhcmdldC5pc19yZWxhdGl2ZV90byhzb3VyY2UpIG9yIHRhcmdldD09c291cmNlOnJhaXNlIFJ1bnRpbWVFcnJvcignVU5TQUZFX1NPVVJDRV9QQVRIJykKICB2YWx1ZT1iYXNlNjQuYjY0ZGVjb2RlKGI2NCx2YWxpZGF0ZT1UcnVlKQogIGlmIGhhc2hsaWIuc2hhMjU2KHZhbHVlKS5oZXhkaWdlc3QoKSE9cGFja2V0WydzaGEyNTYnXVtyZWxdOnJhaXNlIFJ1bnRpbWVFcnJvcignU09VUkNFX0hBU0hfTUlTTUFUQ0gnKQogIHRhcmdldC5wYXJlbnQubWtkaXIocGFyZW50cz1UcnVlLGV4aXN0X29rPVRydWUpO3RhcmdldC53cml0ZV9ieXRlcyh2YWx1ZSkKIGdvPVBhdGguaG9tZSgpLycuY2FjaGUvY29kZXgtZ28tMS4yNi4zL2dvL2Jpbi9nbyc7Z29mbXQ9Z28ucGFyZW50Lydnb2ZtdCcKIGlmIG5vdCBnby5pc19maWxlKCkgb3Igbm90IGdvZm10LmlzX2ZpbGUoKTpyYWlzZSBSdW50aW1lRXJyb3IoJ0NBQ0hFRF9HT18xXzI2XzNfVU5BVkFJTEFCTEVfTk9fSU5TVEFMTCcpCiBpZiBzaGEoZ28pIT1vcmFjbGVbJ3Byb3ZlbmFuY2UnXVsnZ29fYmluYXJ5X3NoYTI1NiddIG9yIHNoYShnb2ZtdCkhPW9yYWNsZVsncHJvdmVuYW5jZSddWydnb2ZtdF9iaW5hcnlfc2hhMjU2J106cmFpc2UgUnVudGltZUVycm9yKCdUT09MQ0hBSU5fT1JBQ0xFX0hBU0hfTUlTTUFUQ0gnKQogZW52PWRpY3Qob3MuZW52aXJvbixHT01BWFBST0NTPScyJyxHT0ZMQUdTPSctcD0yJyxHT1RPT0xDSEFJTj0nbG9jYWwnLEdPUFJPWFk9J29mZicsR09TVU1EQj0nb2ZmJyxQQVRIPXN0cihnby5wYXJlbnQpKyc6Jytvcy5lbnZpcm9uLmdldCgnUEFUSCcsJy91c3IvYmluOi9iaW4nKSkKIHJlY2VpcHRbJ2Vudmlyb25tZW50J109e2s6ZW52W2tdIGZvciBrIGluICgnR09NQVhQUk9DUycsJ0dPRkxBR1MnLCdHT1RPT0xDSEFJTicsJ0dPUFJPWFknLCdHT1NVTURCJyl9O3JlY2VpcHRbJ2FmZmluaXR5X2NwdXMnXT1zb3J0ZWQob3Muc2NoZWRfZ2V0YWZmaW5pdHkoMCkpWzoyXQogcmVjZWlwdFsnZ29fdmVyc2lvbiddPWNvbW1hbmQoJ2dvLXZlcnNpb24nLFtzdHIoZ28pLCd2ZXJzaW9uJ10sc291cmNlLDE1KS5zdHJpcCgpO3JlY2VpcHRbJ2dvX3NoYTI1NiddPXNoYShnbyk7cmVjZWlwdFsnZ29mbXRfc2hhMjU2J109c2hhKGdvZm10KQogaWYgcmVjZWlwdFsnZ29fdmVyc2lvbiddIT0nZ28gdmVyc2lvbiBnbzEuMjYuMyBsaW51eC9hbWQ2NCc6cmFpc2UgUnVudGltZUVycm9yKCdHT19WRVJTSU9OX01JU01BVENIJykKIGNvbW1hbmQoJ2dvZm10Jyxbc3RyKGdvZm10KSwnLXcnXStvcmFjbGVbJ3Byb3ZlbmFuY2UnXVsnZm9ybWF0X3BhdGhzJ10sc291cmNlLDQ1KQogZm9ybWF0dGVkPXtyZWw6c2hhKHNvdXJjZS9yZWwpIGZvciByZWwgaW4gcGFja2V0WydmaWxlcyddfQogaWYgZm9ybWF0dGVkIT1vcmFjbGVbJ2ZpbmFsX3NvdXJjZV9zaGEyNTYnXTpyYWlzZSBSdW50aW1lRXJyb3IoJ0ZPUk1BVFRFRF9TT1VSQ0VfT1JBQ0xFX01JU01BVENIJykKIHJlY2VpcHRbJ3NvdXJjZV9jb3VudCddPWxlbihmb3JtYXR0ZWQpO3JlY2VpcHRbJ2Zvcm1hdF9wYXRoX2NvdW50J109bGVuKG9yYWNsZVsncHJvdmVuYW5jZSddWydmb3JtYXRfcGF0aHMnXSk7cmVjZWlwdFsnZm9ybWF0dGVkX3NvdXJjZV9zaGEyNTYnXT1mb3JtYXR0ZWQ7cmVjZWlwdFsnb3JhY2xlX3NoYTI1NiddPU9SQUNMRQogKHNvdXJjZS8nYmluJykubWtkaXIobW9kZT0wbzcwMCkKIGNvbW1hbmQoJ25leHVzLWJ1aWxkJyxbc3RyKGdvKSwnYnVpbGQnLCctdHJpbXBhdGgnLCctYnVpbGR2Y3M9ZmFsc2UnLCctbycsc3RyKHNvdXJjZS8nYmluL25leHVzJyksJy4vY21kL3NlcnZlciddLHNvdXJjZS8nbmV4dXMnLDQ4MCkKIGNvbW1hbmQoJ3NlbnRyeS1idWlsZCcsW3N0cihnbyksJ2J1aWxkJywnLXRyaW1wYXRoJywnLWJ1aWxkdmNzPWZhbHNlJywnLW8nLHN0cihzb3VyY2UvJ2Jpbi9zZW50cnknKSwnLi9jbWQvYWdlbnQnXSxzb3VyY2UvJ3NlbnRyeScsNDgwKQogaWYge3JlbDpzaGEoc291cmNlL3JlbCkgZm9yIHJlbCBpbiBwYWNrZXRbJ2ZpbGVzJ119IT1mb3JtYXR0ZWQ6cmFpc2UgUnVudGltZUVycm9yKCdCVUlMRF9DSEFOR0VEX1NPVVJDRScpCiBjb21tYW5kKCdwcmVwYXJlLW1hbmlmZXN0Jyxbc3lzLmV4ZWN1dGFibGUsc3RyKHNvdXJjZS8nc2NyaXB0cy9yZWFsaXR5L3ByZXBhcmVfaW5mcmFfbWFuaWZlc3QucHknKSxSVU4rJy1zb3VyY2UwOC0nK0VYUEVDVEVEXSxzb3VyY2UsMzApCiBtYW5pZmVzdD1qc29uLmxvYWRzKChzb3VyY2UvJ2luZnJhLWJ1aWxkLmpzb24nKS5yZWFkX3RleHQoKSkKIGlmIGFueShmb3JtYXR0ZWQuZ2V0KHJlbCkhPWRpZ2VzdCBmb3IgcmVsLGRpZ2VzdCBpbiBtYW5pZmVzdFsnc291cmNlX2ZpbGVzJ10uaXRlbXMoKSk6cmFpc2UgUnVudGltZUVycm9yKCdNQU5JRkVTVF9PUkFDTEVfTUlTTUFUQ0gnKQogcmVjZWlwdFsnYmluYXJpZXMnXT17bmFtZTp7J3NoYTI1Nic6c2hhKHNvdXJjZS8nYmluJy9uYW1lKSwnYnl0ZXMnOihzb3VyY2UvJ2JpbicvbmFtZSkuc3RhdCgpLnN0X3NpemV9IGZvciBuYW1lIGluICgnbmV4dXMnLCdzZW50cnknKX0KIHJlY2VpcHRbJ21hbmlmZXN0X3NoYTI1NiddPXNoYShzb3VyY2UvJ2luZnJhLWJ1aWxkLmpzb24nKTtyZWNlaXB0WydzdGF0dXMnXT0nQlVJTERfUEFTU19TT1VSQ0VfQk9VTkQnO3JlY2VpcHRbJ2ZpbmlzaGVkX3VuaXgnXT10aW1lLnRpbWUoKTt3cml0ZWooJ2J1aWxkLXJlY2VpcHQuanNvbicscmVjZWlwdCkKIGJ1bmRsZT1yb290Lydjb21waWxlZC1idW5kbGUudGFyLmd6Jwogd2l0aCB0YXJmaWxlLm9wZW4oYnVuZGxlLCd3Omd6Jyxjb21wcmVzc2xldmVsPTEpIGFzIGFyY2hpdmU6CiAgYXJjaGl2ZS5hZGQoc291cmNlLGFyY25hbWU9J3NvdXJjZScscmVjdXJzaXZlPVRydWUpCiAgYXJjaGl2ZS5hZGQocm9vdC8nYnVpbGQtcmVjZWlwdC5qc29uJyxhcmNuYW1lPSdidWlsZC1yZWNlaXB0Lmpzb24nKQogIGZvciBsb2cgaW4gcm9vdC5nbG9iKCcqLmxvZycpOmFyY2hpdmUuYWRkKGxvZyxhcmNuYW1lPSdsb2dzLycrbG9nLm5hbWUpCiBleHBvcnQ9eydzY2hlbWEnOjEsJ3N0YXR1cyc6cmVjZWlwdFsnc3RhdHVzJ10sJ3J1bl9pZCc6UlVOLCdyb290JzpzdHIocm9vdCksJ25vZGUnOnJlY2VpcHRbJ25vZGUnXSwnYnVuZGxlJzpzdHIoYnVuZGxlKSwnYnVuZGxlX2J5dGVzJzpidW5kbGUuc3RhdCgpLnN0X3NpemUsJ2J1bmRsZV9zaGEyNTYnOnNoYShidW5kbGUpLCdyZWNlaXB0X3NoYTI1Nic6c2hhKHJvb3QvJ2J1aWxkLXJlY2VpcHQuanNvbicpLCdhcmNoaXZlX3NoYTI1Nic6RVhQRUNURUQsJ2JpbmFyaWVzJzpyZWNlaXB0WydiaW5hcmllcyddfQogd3JpdGVqKCdleHBvcnQtcmVjZWlwdC5qc29uJyxleHBvcnQpO3ByaW50KGpzb24uZHVtcHMoZXhwb3J0KSxmbHVzaD1UcnVlKQpleGNlcHQgRXhjZXB0aW9uIGFzIGVycm9yOgogcmVjZWlwdFsnc3RhdHVzJ109J0JVSUxEX0JMT0NLRURfT1JfRkFJTEVEJztyZWNlaXB0WydleGNlcHRpb25fdHlwZSddPXR5cGUoZXJyb3IpLl9fbmFtZV9fO3JlY2VpcHRbJ2Vycm9yJ109c3RyKGVycm9yKVs6MjQwXTtyZWNlaXB0WydmaW5pc2hlZF91bml4J109dGltZS50aW1lKCk7d3JpdGVqKCdidWlsZC1yZWNlaXB0Lmpzb24nLHJlY2VpcHQpCiBwcmludChqc29uLmR1bXBzKHsnc2NoZW1hJzoxLCdydW5faWQnOlJVTiwnc3RhdHVzJzpyZWNlaXB0WydzdGF0dXMnXSwnbm9kZSc6cmVjZWlwdFsnbm9kZSddLCdyb290JzpzdHIocm9vdCksJ3JlY2VpcHRfc2hhMjU2JzpzaGEocm9vdC8nYnVpbGQtcmVjZWlwdC5qc29uJyksJ2Vycm9yJzpyZWNlaXB0WydlcnJvciddLCdjb21tYW5kcyc6cmVjZWlwdFsnY29tbWFuZHMnXX0pLGZsdXNoPVRydWUpCg=="
ROOT=Path.cwd();result={'schema':1,'run_id':RUN,'status':'STARTED','actual_head':platform.node(),'archive_sha256':None,'started_unix':time.time(),'steps':[],'application_launch_authorized':True,'application_probe_started':False,'policy_changes':False,'installs':False};staging=None;staging_id=None;peer_root=None;target=None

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
 if platform.system()!='Linux' or os.geteuid()!=0 or platform.node()!='vps-5a8c6940':raise RuntimeError('AUTHORITATIVE_ROOT_HEAD_PARENT_REQUIRED')
 closure=json.loads((ROOT/'source08-closure.json').read_text())
 if closure.get('state')!='MASTER_SOURCE_CLOSED' or closure.get('run_id')!=RUN or not closure.get('master_release_reference'):raise RuntimeError('EXPLICIT_MASTER_SOURCE08_CLOSURE_REQUIRED')
 ARCHIVE=closure['archive_sha256'];ORACLE=closure['format_oracle_sha256']
 if not re.fullmatch('[0-9a-f]{64}',ARCHIVE) or not re.fullmatch('[0-9a-f]{64}',ORACLE):raise RuntimeError('INVALID_CLOSURE_HASH')
 result.update(archive_sha256=ARCHIVE,format_oracle_sha256=ORACLE,master_release_reference=closure['master_release_reference'])
 blob=(ROOT/'source08-packet.json.z').read_bytes();ob=(ROOT/'format-oracle-08.json').read_bytes()
 if hashlib.sha256(blob).hexdigest()!=ARCHIVE or hashlib.sha256(ob).hexdigest()!=ORACLE:raise RuntimeError('IMMUTABLE_INPUT_HASH_MISMATCH')
 packet=json.loads(__import__('zlib').decompress(blob))
 required={"nexus/internal/ddos/detector.go":"5510798143573b94ea537b13f347be49fe6560950bb6bbead44c89873445aac2","nexus/internal/ddos/engine.go":"ba0388e433576f0c2221925c44de729fb8c5c05f06137a361c22b0712e1fcc5e","nexus/cmd/server/middleware/middleware.go":"ac46a1e6f9395d55770c63c724e4ce6307f47ee72b574682990db61a5b0cf5be","nexus/cmd/server/middleware/middleware_test.go":"28d59bc8bf280cfd78d1ead5d7aeddef51f7f8a78a3a3569db8c75971ae35c3a","nexus/internal/ddos/request_ownership_property_test.go":"71f78324eb144574176a17f8651461373941ea32b13a561294d155412e3f72d7","nexus/cmd/server/middleware/ddos_ownership_property_test.go":"058da3f692f61579569abd69776b2983d9362deec58660a913c0578d37e61138","sentry/cmd/agent/main.go":"9057ca7aa8b0aee0dff021539093841b4b10431fa4552ba60effbf86276ef8c0","sentry/cmd/agent/initial_heartbeat_connect_test.go":"47e4205d772152a44ed06e1764f1c2effd07b766164dd30771f0ba417756d413","nexus/internal/ddos/volume_direction_property_test.go":"71ebd0f27fccbd9d7d19fca74314c346de5b40ee029226343e1db9a328fa8fd0","nexus/cmd/server/middleware/ddos_volume_direction_property_test.go":"ea3e5b72cb9714f66f03ddc4deac9fec08a0a81a0f74fb39a66f0121c0e72121","sentry/cmd/agent/heartbeat_telemetry_property_test.go":"4b33717c410fa489b09db8d465310806bb069b3841575c98e0ff8f64992c533a","scripts/reality/elastic_ssh.py":"8aab728077ce449f891bf18d9c3a8c6a64d6fb7998c03c9b05ecce18e6827822","scripts/reality/test_elastic_ssh.py":"77a69fea6e039d2c3b36717e14ee7527b2d088c85bd3afa24469be1f8d7fb6d3","scripts/reality/infrastructure_probe.py":"a697ab8dbc0cbcfce8a32fb4abc1f852d66f43bfcf552f3579c5325fa163a91a"}
 for rel,digest in required.items():
  if hashlib.sha256(base64.b64decode(packet['files'][rel],validate=True)).hexdigest()!=digest:raise RuntimeError('FROZEN_SOURCE08_REQUIRED_INPUT_MISMATCH')
 for name,digest in {'infrastructure_probe.py':'a697ab8dbc0cbcfce8a32fb4abc1f852d66f43bfcf552f3579c5325fa163a91a','test_infrastructure_localhost.py':'5a4785822af735c6732f83db0352c6eb657d23ccac6d0f59816ed559cc77a13d'}.items():
  if sha(ROOT/name)!=digest:raise RuntimeError('FROZEN_HARNESS_INPUT_MISMATCH')
 from distribute_snapshot import registered_targets
 targets=registered_targets();target=next((x for x in targets if x['name']=='node-12'),None)
 if target is None:raise RuntimeError('REGISTERED_NODE12_NOT_AVAILABLE')
 result['registered_build_target']=target['name'];result['registry_host_sha256']=hashlib.sha256(target['host'].encode()).hexdigest()
 ssh=['ssh','-T','-p','2222','-o','BatchMode=yes','-o','StrictHostKeyChecking=yes','-o','ConnectTimeout=8','ms-terminal@'+target['host']]
 code=base64.b64decode(PEER_TEMPLATE_B64).decode('utf-8').replace('__RUN__',repr(RUN)).replace('__ARCHIVE__',repr(ARCHIVE)).replace('__ORACLE__',repr(ORACLE))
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
 retrieve="import base64,json,pathlib; r=pathlib.Path("+repr(peer_root)+"); names=['build-receipt.json']+[p.name for p in r.glob('*.log')]; print(json.dumps({n:base64.b64encode((r/n).read_bytes()).decode() for n in names}))"
 meta=json.loads(transport('build-metadata',ssh+['python3 -c '+shlex.quote(retrieve)],timeout=45))
 if hashlib.sha256(base64.b64decode(meta['build-receipt.json'],validate=True)).hexdigest()!=export['receipt_sha256']:raise RuntimeError('EARLY_BUILD_RECEIPT_HASH_MISMATCH')
 for name,value in meta.items():
  if name!='build-receipt.json' and not re.fullmatch('[a-z-]+[.](stdout|stderr)[.]log',name):raise RuntimeError('UNSAFE_BUILD_METADATA_NAME')
  with (ROOT/(RUN+'-early-'+name)).open('xb') as f:f.write(base64.b64decode(value,validate=True))
 from concurrent.futures import ThreadPoolExecutor
 chunk_size=(export['bundle_bytes']+3)//4
 def fetch_chunk(index):
  offset=index*chunk_size;length=min(chunk_size,export['bundle_bytes']-offset)
  for attempt in range(1,3):
   label='bundle-chunk-'+str(index)+'-attempt-'+str(attempt);part=ROOT/(RUN+'-'+label+'.part');err=ROOT/(RUN+'-'+label+'.stderr');started=time.monotonic()
   code="import os,pathlib,sys; p=pathlib.Path("+repr(export['bundle'])+"); f=p.open('rb'); f.seek("+str(offset)+"); b=f.read("+str(length)+"); sys.stdout.buffer.write(b); sys.stdout.buffer.flush()"
   timed_out=False
   with part.open('xb') as out,err.open('xb') as error:
    process=subprocess.Popen(ssh+['python3 -c '+shlex.quote(code)],stdin=subprocess.DEVNULL,stdout=out,stderr=error,start_new_session=True)
    try:process.wait(timeout=240)
    except subprocess.TimeoutExpired:
     os.killpg(process.pid,signal.SIGKILL);process.wait(timeout=10);timed_out=True
   step={'label':label,'exit_code':process.returncode,'timed_out':timed_out,'seconds':time.monotonic()-started,'offset':offset,'expected_bytes':length,'received_bytes':part.stat().st_size,'sha256':sha(part),'stderr_sha256':sha(err)}
   writej(RUN+'-'+label+'.json',step);result['steps'].append(step)
   if not timed_out and process.returncode==0 and part.stat().st_size==length:return part
  raise RuntimeError('BUNDLE_CHUNK_'+str(index)+'_FAILED_ARTIFACTS_RETAINED')
 progress('parallel-transfer-start',{'chunks':4,'chunk_bytes':chunk_size,'peer_retained_on_failure':True})
 with ThreadPoolExecutor(max_workers=4) as pool:parts=list(pool.map(fetch_chunk,range(4)))
 with bundle.open('xb') as out:
  for part in parts:
   with part.open('rb') as chunk:shutil.copyfileobj(chunk,out,1048576)
 if bundle.stat().st_size!=export['bundle_bytes'] or sha(bundle)!=export['bundle_sha256']:raise RuntimeError('COMPILED_BUNDLE_COPY_HASH_MISMATCH')
 result['bundle_transfer_verified']=True
 result['copied_bundle_sha256']=sha(bundle);progress('bundle-verified',{'target':target['name'],'bytes':bundle.stat().st_size,'sha256':sha(bundle),'binaries':export['binaries']})
 account=pwd.getpwnam('nobody')
 if account.pw_uid<=0 or account.pw_gid<=0:raise RuntimeError('EXISTING_NONPRIVILEGED_ACCOUNT_REQUIRED')
 staging=Path(tempfile.mkdtemp(prefix=RUN+'-head-',dir='/tmp'));os.chmod(staging,0o700);s=staging.lstat();staging_id=(s.st_dev,s.st_ino)
 with tarfile.open(bundle,'r:gz') as archive:
  members=archive.getmembers()
  if len(members)>2500 or sum(m.size for m in members)>256*1024*1024:raise RuntimeError('BUNDLE_ENTRY_OR_SIZE_BOUND')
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
 if sha(probe)!='a697ab8dbc0cbcfce8a32fb4abc1f852d66f43bfcf552f3579c5325fa163a91a':raise RuntimeError('FROZEN_CORRECTED_PROBE_HASH_MISMATCH')
 focused=staging/'test_infrastructure_localhost.py';focused.write_bytes((ROOT/'test_infrastructure_localhost.py').read_bytes());os.chown(focused,account.pw_uid,account.pw_gid);os.chmod(focused,0o400)
 def drop():
  os.umask(0o077);os.setgroups([]);os.setresgid(account.pw_gid,account.pw_gid,account.pw_gid);os.setresuid(account.pw_uid,account.pw_uid,account.pw_uid)
  if len(os.sched_getaffinity(0))>2:os.sched_setaffinity(0,set(sorted(os.sched_getaffinity(0))[:2]))
  status=Path('/proc/self/status').read_text();fields=dict((line.split(':',1)[0],line.split(':',1)[1].strip()) for line in status.splitlines() if ':' in line)
  if os.getuid()!=account.pw_uid or os.geteuid()!=account.pw_uid or os.getgroups() or int(fields['CapEff'],16) or int(fields['CapPrm'],16):raise RuntimeError('NONPRIVILEGED_EXECUTION_REQUIRED')
 environment={'PATH':'/usr/local/bin:/usr/bin:/bin','HOME':str(staging),'TMPDIR':str(staging),'LC_ALL':'C','PYTHONDONTWRITEBYTECODE':'1','GOMAXPROCS':'2'}
 focused_evidence=staging/'focused-evidence.json'
 focused_argv=[str(Path(sys.executable).resolve()),'-I',str(focused),'--probe',str(probe),'--bwrap','/usr/bin/bwrap','--output',str(focused_evidence)]
 progress('focused-start',{'helper_sha256':sha(probe),'test_sha256':sha(focused),'actual_head':platform.node(),'uid':account.pw_uid})
 proc=subprocess.Popen(focused_argv,cwd=str(staging),env=environment,stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.PIPE,preexec_fn=drop,start_new_session=True)
 try:stdout,stderr=proc.communicate(timeout=25)
 except subprocess.TimeoutExpired:
  os.killpg(proc.pid,signal.SIGKILL);stdout,stderr=proc.communicate(timeout=3);result['focused_wrapper_timeout']=True
 for label,value in [('focused-stdout',stdout),('focused-stderr',stderr)]:
  with (ROOT/(RUN+'-'+label+'.log')).open('xb') as f:f.write(value)
 if not focused_evidence.is_file():raise RuntimeError('NO_FOCUSED_ISOLATION_EVIDENCE')
 fb=focused_evidence.read_bytes()
 with (ROOT/(RUN+'-focused-evidence.json')).open('xb') as f:f.write(fb)
 fe=json.loads(fb);result['focused']={'exit_code':proc.returncode,'evidence_sha256':hashlib.sha256(fb).hexdigest(),'status':fe.get('status'),'checks':{k:v.get('status') for k,v in fe.get('checks',{}).items()},'temporary_state_removed':fe.get('temporary_state_removed')}
 if proc.returncode or fe.get('status')!='PASS' or not fe.get('temporary_state_removed') or len(fe.get('checks',{}))!=5 or any(c.get('status')!='PASS' for c in fe['checks'].values()):raise RuntimeError('FOCUSED_ISOLATION_RESOLUTION_OR_NEGATIVE_ROUTE_FAILURE')
 progress('focused-finished',result['focused'])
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
 for rel,digest in oracle['final_source_sha256'].items():
  if sha(source/rel)!=digest:raise RuntimeError('SOURCE_CHANGED_DURING_PROBE')
 for name,info in export['binaries'].items():
  if sha(source/'bin'/name)!=info['sha256']:raise RuntimeError('BINARY_CHANGED_DURING_PROBE')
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
 if peer_root is not None and target is not None and re.fullmatch('/tmp/'+RUN+r'-[A-Za-z0-9_-]+',peer_root) and result.get('bundle_transfer_verified'):
  try:
   cleanup="import pathlib,shutil; p=pathlib.Path("+repr(peer_root)+"); assert p.parent==pathlib.Path('/tmp') and p.name.startswith("+repr(RUN+'-')+") and p.is_dir() and not p.is_symlink() and shutil.rmtree.avoids_symlink_attacks; shutil.rmtree(p); print('PEER_TEMP_REMOVED',not p.exists())"
   clean=transport('peer-cleanup',ssh+['python3 -c '+shlex.quote(cleanup)],timeout=20);result['peer_temporary_state_removed']=b'PEER_TEMP_REMOVED True' in clean
  except Exception as error:result['peer_cleanup_error']=type(error).__name__;result['peer_temporary_state_removed']=False
 if peer_root is not None and not result.get('bundle_transfer_verified'):result['peer_artifacts_retained_for_recovery']=peer_root
 result['finished_unix']=time.time();writej(RUN+'-result.json',result)
 print(json.dumps({'run_id':RUN,'status':result['status'],'head':result['actual_head'],'probe_status':result.get('probe_status'),'error':result.get('error'),'head_cleanup':result.get('head_temporary_state_removed'),'peer_cleanup':result.get('peer_temporary_state_removed')}),flush=True)
