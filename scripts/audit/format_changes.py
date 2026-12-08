"""Return hash-bound gofmt edits; caller applies changes locally."""
import difflib,hashlib,json,subprocess
from pathlib import Path
from cluster_bootstrap import ensure_go
ROOT=Path(__file__).resolve().parents[2]
def main():
 gofmt=str(Path(ensure_go()).with_name('gofmt'))
 for name in json.loads((ROOT/'audit-format-files.json').read_text()):
  before=(ROOT/name).read_bytes();p=subprocess.run([gofmt],input=before,stdout=subprocess.PIPE,stderr=subprocess.PIPE,check=True);after=p.stdout
  left=before.decode().splitlines(keepends=True);right=after.decode().splitlines(keepends=True)
  edits=[[a,b,right[c:d]] for kind,a,b,c,d in difflib.SequenceMatcher(None,left,right,autojunk=False).get_opcodes() if kind!='equal']
  print('AUDIT_FORMAT_FILE_JSON '+json.dumps(dict(path=name,input_sha256=hashlib.sha256(before).hexdigest(),sha256=hashlib.sha256(after).hexdigest(),edits=edits),separators=(',',':')),flush=True)
 return 0
if __name__=='__main__':raise SystemExit(main())
