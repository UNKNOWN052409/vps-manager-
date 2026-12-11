"""Derive package imports from Go AST; reject imports of retired packages."""
import hashlib,json,subprocess
from pathlib import Path
from cluster_bootstrap import ensure_go
ROOT=Path(__file__).resolve().parents[2]
def main():
 go=ensure_go();p=subprocess.run([go,'run','scripts/audit/package_graph.go','-root',str(ROOT)],cwd=ROOT,text=True,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=120)
 if p.returncode:print(p.stderr);return p.returncode
 graph=json.loads(p.stdout);policy=json.loads((ROOT/'audit/context/policy.json').read_text());modules={}
 for manifest in ROOT.glob('**/go.mod'):
  relative=manifest.parent.relative_to(ROOT).as_posix()
  if relative not in ['nexus','sentry','client','protocol','chaos/harness','scale_test']:continue
  for line in manifest.read_text().splitlines():
   words=line.split()
   if words and words[0]=='module':modules[relative]=words[1];break
 retired={}
 for directory in policy['retired_code_paths']:
  module=next(m for m in modules if directory.startswith(m+'/'))
  retired[directory]=modules[module]+directory[len(module):]
 references=[dict(importer=package['directory'],target=target) for package in graph['packages'] for target in package['imports'] if target in retired.values()]
 report=dict(exit_code=int(bool(references)),method='Go AST imports across workspace source and tests, including all build-tag files; not dynamic or external operational reachability.',packages=len(graph['packages']),files=len(graph['source_hashes']),source_hash_manifest_sha256=hashlib.sha256(json.dumps(graph['source_hashes'],sort_keys=True).encode()).hexdigest(),retired_package_import_paths=retired,retired_references=references,remaining_unimported_internal_packages=[dict(directory=p['directory'],bytes=p['bytes'],files=len(p['files'])) for p in graph['packages'] if p['no_external_importer']])
 print('AUDIT_GRAPH_JSON '+json.dumps(report,separators=(',',':')),flush=True);return report['exit_code']
if __name__=='__main__':raise SystemExit(main())
