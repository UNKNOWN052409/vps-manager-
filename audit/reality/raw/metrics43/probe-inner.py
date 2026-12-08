import os,sys,json,socket,subprocess,pathlib
p=pathlib.Path
parent=json.loads(os.environ['METRICS43_PARENT_NS'])
status=dict(l.split(':',1) for l in p('/proc/self/status').read_text().splitlines() if ':' in l)
ns={n:os.readlink('/proc/self/ns/'+n) for n in parent}
interfaces=[n for _,n in socket.if_nameindex()]
meta={'uid':os.getuid(),'euid':os.geteuid(),'gid':os.getgid(),'groups':os.getgroups(),'CapEff':int(status['CapEff'],16),'CapPrm':int(status['CapPrm'],16),'NoNewPrivs':int(status['NoNewPrivs']),'namespaces':ns,'namespace_changed':{n:parent[n]!=ns[n] for n in ns},'interfaces':interfaces,'affinity':sorted(os.sched_getaffinity(0))}
try:
 p('/source/.metrics43-write-probe').write_text('forbidden')
 meta['readonly_source']=False
except OSError:meta['readonly_source']=True
p('/work/isolation.json').write_text(json.dumps(meta))
if os.geteuid()==0 or meta['CapEff'] or meta['CapPrm'] or interfaces!=['lo'] or not all(meta['namespace_changed'].values()) or not meta['readonly_source'] or len(meta['affinity'])>2:raise RuntimeError('isolation gate failed')
proc=subprocess.run(sys.argv[1:])
raise SystemExit(proc.returncode)
