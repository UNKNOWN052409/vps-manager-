import hashlib,json,pathlib,platform,time
root=pathlib.Path("/root/projects")/"reality-application08-20261207-79e85ff1"
run="application08-20261207-79e85ff1"
result={"schema":1,"scope":"Read-only original compiled bundle recovery inspection; no build or application launch","head":platform.node(),"started_unix":time.time()}
assert platform.node()=="vps-5a8c6940"
p=root/(run+"-result.json")
result["original_result_sha256"]=hashlib.sha256(p.read_bytes()).hexdigest()
old=json.loads(p.read_text())
export=old.get("build_export",{})
result["original_status"]=old.get("status");result["export"]=export
bundle=root/(run+"-compiled-bundle.tar.gz")
result["partial_exists"]=bundle.is_file() and not bundle.is_symlink()
if result["partial_exists"]:
 h=hashlib.sha256()
 with bundle.open("rb") as f:
  for b in iter(lambda:f.read(1048576),b""):h.update(b)
 result["partial_bytes"]=bundle.stat().st_size;result["partial_sha256"]=h.hexdigest()
 result["exact_complete_bundle_match"]=result["partial_bytes"]==export.get("bundle_bytes") and h.hexdigest()==export.get("bundle_sha256")
result["peer_cleanup"]=old.get("peer_temporary_state_removed")
result["finished_unix"]=time.time()
(pathlib.Path(__file__).resolve().parent/"inspection.json").write_text(json.dumps(result,indent=2)+chr(10))
print(json.dumps(result),flush=True)
