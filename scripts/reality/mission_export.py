#!/usr/bin/env python3
"""Export bounded validation evidence, not source trees or compiler products."""
from pathlib import Path
import hashlib
import json
import tarfile

ROOT = Path('/root/projects/vps-manager-latest/audit/reality/mission-20261208')
OUTPUT = ROOT/'validation-evidence.tar.gz'


def main():
    records = []
    selected = []
    for scope in ('validation', 'validation-v2'):
        base = ROOT/scope
        for path in sorted(base.rglob('*')):
            if not path.is_file() or path.is_symlink():
                continue
            parts = path.relative_to(base).parts
            if any(part in ('staged-source', 'inherited-source', '__pycache__') for part in parts):
                continue
            if path.suffix not in ('.json', '.log', '.go'):
                continue
            data = path.read_bytes()
            records.append({'path':path.relative_to(ROOT).as_posix(),
                            'bytes':len(data),'sha256':hashlib.sha256(data).hexdigest()})
            selected.append(path)
    if sum(r['bytes'] for r in records)>64*1024*1024 or len(records)>300:
        raise ValueError('evidence export bound')
    with tarfile.open(OUTPUT, 'x:gz') as archive:
        for path in selected:
            archive.add(path,arcname=path.relative_to(ROOT).as_posix(),recursive=False)
    manifest={'schema':1,'files':records,'archive_sha256':hashlib.sha256(OUTPUT.read_bytes()).hexdigest(),
              'archive_bytes':OUTPUT.stat().st_size,'scope':'Raw receipts, logs, source manifest and formatter outputs; no compiler binaries or source-tree export'}
    (ROOT/'validation-evidence.json').write_text(json.dumps(manifest,indent=2)+'\n')
    print(json.dumps({k:v for k,v in manifest.items() if k!='files'}),flush=True)


if __name__=='__main__':
    main()
