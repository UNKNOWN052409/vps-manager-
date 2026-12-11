"""Collect actionable baseline failures and a complete all-build-tag import graph."""
import base64,json,os,subprocess,zlib
from pathlib import Path
from cluster_bootstrap import ensure_go
ROOT=Path(__file__).resolve().parents[2]
go=ensure_go()
report={"tests":{}}
for module in ("nexus","sentry"):
    run=subprocess.run([go,"test","-json","-count=1","-timeout=180s","./..."],cwd=ROOT/module,text=True,stdout=subprocess.PIPE,stderr=subprocess.STDOUT)
    outputs={}
    failures=[]
    for line in run.stdout.splitlines():
        try: event=json.loads(line)
        except ValueError: continue
        key=(event.get("Package",""),event.get("Test",""))
        if event.get("Action")=="output": outputs.setdefault(key,[]).append(event.get("Output",""))
        if event.get("Action")=="fail":
            text="".join(outputs.get(key,[]))
            failures.append({"package":key[0],"test":key[1],"output":text[-8000:]})
    report["tests"][module]={"exit_code":run.returncode,"failures":failures}
    print(module,json.dumps(report["tests"][module]),flush=True)
graph=subprocess.run([go,"run","scripts/audit/package_graph.go"],cwd=ROOT,text=True,stdout=subprocess.PIPE,stderr=subprocess.PIPE)
if graph.returncode: raise RuntimeError(graph.stderr)
report["package_graph"]=json.loads(graph.stdout)
package_rows=report["package_graph"]["packages"]
print("ORPHAN_PACKAGES",json.dumps([{k:p[k] for k in ("directory","bytes","lines")} for p in package_rows if p["no_external_importer"]]),flush=True)
print("AUDIT_DIAGNOSTICS_BLOB "+base64.b64encode(zlib.compress(json.dumps(report).encode())).decode(),flush=True)
