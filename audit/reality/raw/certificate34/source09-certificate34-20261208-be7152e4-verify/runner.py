import importlib.util,json,os,shutil,sys,tempfile
from pathlib import Path
spec=importlib.util.spec_from_file_location('probe',Path(__file__).with_name('capture_probe.py'));p=importlib.util.module_from_spec(spec);spec.loader.exec_module(p)
base=Path(__file__).parent;mode=sys.argv[1];source=base/'source';out=base/('output-'+mode);out.mkdir(mode=0o700)
meta=p.validate_manifest(source/'infra-build.json',source,{n:source/'bin'/n for n in ('nexus','sentry')});meta.update(mode=mode,parent_netns=os.readlink('/proc/self/ns/net'),parent_pidns=os.readlink('/proc/self/ns/pid'))
with tempfile.TemporaryDirectory(prefix='certificate34-',dir=base) as temp:
 root=Path(temp);packet=root/'packet';work=root/'work';packet.mkdir(mode=0o700);work.mkdir(mode=0o700)
 shutil.copyfile(source/'bin/nexus',packet/'nexus');(packet/'nexus').chmod(0o500)
 for src,dst in [('diagnostic_worker.py','probe.py'),('capture_probe.py','capture_probe.py')]:shutil.copyfile(base/src,packet/dst)
 (packet/'metadata.json').write_text(json.dumps(meta))
 try:
  observed=p.supervise(p.sandbox_command('/usr/bin/bwrap',packet,work),50)
  for s in ('stdout','stderr'):(out/('supervisor.'+s+'.log')).write_bytes(observed[s])
  (out/'supervisor.json').write_text(json.dumps({k:v for k,v in observed.items() if k not in ('stdout','stderr')},indent=2)+'\n')
 finally:
  if (work/'artifacts').is_dir():shutil.copytree(work/'artifacts',out/'artifacts')
  (out/'export-before-temporary-cleanup.json').write_text(json.dumps({'work_exists_at_export':work.exists(),'artifacts_exported':(out/'artifacts').is_dir(),'uid':os.getuid()})+'\n')
(out/'temporary-state-removed.json').write_text(json.dumps({'removed':not root.exists()})+'\n')
sys.exit(observed['returncode'] if not observed['deadline_or_output_bound_hit'] else 124)
