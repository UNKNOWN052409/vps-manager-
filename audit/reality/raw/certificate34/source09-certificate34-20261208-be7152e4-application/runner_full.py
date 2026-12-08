import importlib.util,json,sys
from pathlib import Path
base=Path(__file__).parent;spec=importlib.util.spec_from_file_location('probe',base/'capture_probe.py');p=importlib.util.module_from_spec(spec);spec.loader.exec_module(p)
output=base/'output-full';output.mkdir(mode=0o700)
exit_code=p.main(['--nexus',str(base/'source/bin/nexus'),'--sentry',str(base/'source/bin/sentry'),'--manifest',str(base/'source/infra-build.json'),'--source-root',str(base/'source'),'--output',str(output/'evidence.json'),'--bwrap','/usr/bin/bwrap','--deadline','180'])
sys.exit(exit_code)
