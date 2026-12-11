import pathlib, json, hashlib, collections, datetime
root = pathlib.Path('/root/projects/omega-objective-20261208/source-final/repo').resolve()
manifest_path = pathlib.Path('/root/projects/omega-objective-20261208/validation-registration/source-manifest.json')
expected = '53ef6c5900b466e42c639a5d64b7957c82c539a386523e8e7bc43c999d8c6b2f'
selected = ['scripts/reality/objective_run.py','scripts/reality/objective_probe.py','scripts/reality/objective_cluster.py','scripts/reality/objective_plan.py','scripts/reality/objective_validate.py']
sha = lambda data: hashlib.sha256(data).hexdigest()
manifest_bytes = manifest_path.read_bytes()
manifest = json.loads(manifest_bytes)
candidates = {'raw_bytes': sha(manifest_bytes), 'raw_without_trailing_newline': sha(manifest_bytes.rstrip(b'\r\n'))}
def canon(value):
    return json.dumps(value, sort_keys=True, separators=(',', ':'), ensure_ascii=False).encode('utf-8')
candidates['canonical_document'] = sha(canon(manifest))
entry_key = None
entries = manifest if isinstance(manifest, list) else None
if isinstance(manifest, dict):
    for key in ('files','entries','source_files','paths'):
        if isinstance(manifest.get(key), (list, dict)):
            entry_key, entries = key, manifest[key]
            break
    filtered = {k:v for k,v in manifest.items() if k not in ('sha256','canonical_sha256','manifest_sha256','source_sha256','canonical_source_sha256')}
    candidates['canonical_document_without_hash_fields'] = sha(canon(filtered))
if entries is not None:
    candidates['canonical_entries'] = sha(canon(entries))
if isinstance(entries, dict):
    rows = [dict(value, path=key) if isinstance(value, dict) else {'path':key,'sha256':value} for key,value in entries.items()]
elif isinstance(entries, list):
    rows = entries
else:
    rows = []
def path_of(row):
    if isinstance(row, dict):
        return next((row[k] for k in ('path','relative_path','file','name') if isinstance(row.get(k), str)), None)
    return None
def digest_of(row):
    if isinstance(row, dict):
        return next((row[k] for k in ('sha256','hash','digest') if isinstance(row.get(k), str)), None)
    return None
paths = [path_of(row) for row in rows]
if rows and all(p is not None for p in paths):
    sorted_rows = sorted(rows, key=path_of)
    candidates['canonical_sorted_entries'] = sha(canon(sorted_rows))
    simple = [{'path':path_of(row),'sha256':digest_of(row)} for row in sorted_rows]
    candidates['canonical_path_sha256_records'] = sha(canon(simple))
    for sep, label in (('  ','sha256sum'), ('\t','path_tab_hash'), (' ','path_space_hash')):
        text = ''.join((digest_of(row) + sep + path_of(row) if label == 'sha256sum' else path_of(row) + sep + digest_of(row)) + '\n' for row in sorted_rows if digest_of(row))
        candidates[label] = sha(text.encode())
counts = collections.Counter()
problems = []
selected_entries = {p:[] for p in selected}
seen = collections.Counter()
for row in rows:
    rel, wanted = path_of(row), digest_of(row)
    if rel in selected_entries:
        selected_entries[rel].append(row)
    if not rel or not wanted:
        counts['malformed'] += 1
        if len(problems) < 12: problems.append({'entry':row,'error':'missing path or hash'})
        continue
    seen[rel] += 1
    candidate = (root / rel).resolve()
    try:
        candidate.relative_to(root)
    except ValueError:
        counts['outside_root'] += 1
        if len(problems) < 12: problems.append({'path':rel,'error':'outside root'})
        continue
    try:
        actual = sha(candidate.read_bytes())
        counts['hashed'] += 1
        if actual.lower() == wanted.lower():
            counts['match'] += 1
        else:
            counts['mismatch'] += 1
            if len(problems) < 12: problems.append({'path':rel,'expected':wanted,'actual':actual})
    except (OSError, ValueError) as exc:
        counts['unreadable'] += 1
        if len(problems) < 12: problems.append({'path':rel,'error':str(exc)})
source_bytes = {rel:(root/rel).read_bytes() for rel in selected}
manifest_metadata = {k:v for k,v in manifest.items() if k != entry_key} if isinstance(manifest, dict) else None
receipt = {
    'schema_version':1,'observed_at_utc':datetime.datetime.now(datetime.timezone.utc).isoformat(),
    'source_root':str(root),'manifest_path':str(manifest_path),'expected_canonical_manifest_sha256':expected,
    'manifest_bytes':len(manifest_bytes),'manifest_hash_candidates':candidates,
    'matching_expected_candidates':[key for key,value in candidates.items() if value == expected],
    'manifest_metadata':manifest_metadata,'entries_key':entry_key,'entries_count':len(rows),
    'unique_paths':len(seen),'duplicate_paths':[p for p,n in seen.items() if n > 1][:12],
    'manifest_file_verification':dict(counts),'problem_samples':problems,
    'selected_files':[{'path':rel,'sha256':sha(data),'bytes':len(data),'lines':len(data.decode('utf-8').splitlines()),'manifest_entries':selected_entries[rel]} for rel,data in source_bytes.items()],
    'selected_files_stable_after_capture':{rel:sha((root/rel).read_bytes()) == sha(data) for rel,data in source_bytes.items()},
    'manifest_stable_after_capture':manifest_path.read_bytes() == manifest_bytes,
    'source_executions':0,'tests_run':0,'semantic_review_completed_by_reader':False
}
print('BEGIN_RECEIPT_V5')
print(json.dumps(receipt, ensure_ascii=False, sort_keys=True))
print('END_RECEIPT_V5')
for rel,data in source_bytes.items():
    print('BEGIN_SOURCE ' + rel)
    for number,line in enumerate(data.decode('utf-8').splitlines(),1):
        print(f'{number:04d} {line}')
    print('END_SOURCE ' + rel)