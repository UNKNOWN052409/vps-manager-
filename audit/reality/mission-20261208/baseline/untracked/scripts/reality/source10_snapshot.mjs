/** SOURCE10 local file I/O only. seal() requires main's quiescent authorization. */
import fs from 'node:fs/promises';
import path from 'node:path';
import crypto from 'node:crypto';
import zlib from 'node:zlib';
export const sha = bytes => crypto.createHash('sha256').update(bytes).digest('hex');
export const canonical = value => JSON.stringify(value) + '\n';
const hex = value => typeof value === 'string' && /^[a-f0-9]{64}$/.test(value);
export function safeRelative(value) {
  if (typeof value !== 'string' || !value || value.includes('\\') || value.includes(':') || value.includes('\0') || value.startsWith('/') || value.split('/').some(x => !x || x === '.' || x === '..')) throw Error('UNSAFE_RELATIVE_PATH');
  return value;
}
export function validateAuthorization(auth, plan, inventoryDigest, now = Date.now()) {
  if (auth.schema !== 1 || auth.task !== 'R46-SOURCE10-INTEGRATION' || auth.action !== 'FREEZE_AND_VALIDATE' || auth.authorized !== true || auth.approved_by !== 'main' || auth.quiescent !== true || typeof auth.authorization_ref !== 'string' || !auth.authorization_ref.trim()) throw Error('MAIN_QUIESCENT_AUTHORIZATION_REQUIRED');
  const issued = Date.parse(auth.issued_at), expires = Date.parse(auth.expires_at);
  if (!Number.isFinite(issued) || !Number.isFinite(expires) || issued > now + 60000 || expires <= now || expires - issued > 86400000) throw Error('AUTHORIZATION_EXPIRED_OR_INVALID');
  if (auth.approved_inventory_sha256 !== inventoryDigest || !hex(inventoryDigest)) throw Error('INVENTORY_NOT_APPROVED');
  if (auth.max_concurrent_jobs !== 2 || auth.total_cpu_affinity !== 2 || plan.max_concurrent_jobs !== 2 || plan.total_cpu_affinity !== 2) throw Error('RESOURCE_LIMIT_MISMATCH');
  for (const id of ['R38', 'R42']) {
    const item = auth.prerequisites?.[id];
    if (item?.complete !== true || !hex(item.receipt_sha256)) throw Error(id + '_QUIESCENT_RECEIPT_REQUIRED');
    safeRelative(item.receipt_path);
    if (!item.receipt_path.startsWith('audit/reality/')) throw Error('UNSAFE_PREREQUISITE_RECEIPT');
  }
  for (const name of ['plan_sha256', 'driver_sha256', 'worker_sha256', 'snapshot_tool_sha256', 'probe_sha256', 'go_sha256', 'bwrap_sha256']) if (!hex(auth[name])) throw Error('PINNED_TOOL_HASH_REQUIRED:' + name);
  if (auth.expected_head !== plan.expected_head || auth.probe_sha256 !== plan.probe_sha256 || auth.bwrap_sha256 !== plan.bwrap_sha256 || auth.go_version !== plan.go_version || typeof auth.go_path !== 'string' || !auth.go_path.startsWith('/') || typeof auth.module_cache !== 'string' || !auth.module_cache.startsWith('/')) throw Error('TOOLCHAIN_OR_HEAD_NOT_PINNED');
}
export async function inventory(repository, plan) {
  const root = await fs.realpath(repository), paths = [], excluded = [];
  const artifact = new RegExp(plan.excluded_binary_pattern);
  const excludedPaths = new Set(plan.excluded_paths || []);
  async function visit(rel) {
    safeRelative(rel);
    const full = path.join(root, ...rel.split('/')), st = await fs.lstat(full);
    if (st.isSymbolicLink()) throw Error('SYMLINK_REFUSED:' + rel);
    if (excludedPaths.has(rel)) { excluded.push({path:rel, reason:'explicit-generated-runtime-artifact'}); return; }
    if (st.isDirectory()) {
      if (plan.excluded_directory_names.includes(path.basename(rel))) { excluded.push({path:rel, reason:'generated-directory'}); return; }
      for (const name of (await fs.readdir(full)).sort()) await visit(rel + '/' + name);
    } else if (st.isFile()) {
      if (artifact.test(rel) || plan.excluded_artifact_extensions.includes(path.extname(rel).toLowerCase())) { excluded.push({path:rel, reason:'preexisting-native-or-archive-artifact'}); return; }
      if ((/(^|\/)\.env($|\.)/.test(rel) && !/\.(example|sample)$/.test(rel)) || /\.(pem|key|p12|pfx|db|sqlite|sqlite3)$/i.test(rel)) throw Error('SENSITIVE_OR_RUNTIME_FILE_REQUIRES_EXPLICIT_SCOPE:' + rel);
      if (st.size > plan.max_file_bytes) throw Error('FILE_SIZE_BOUND:' + rel);
      paths.push(rel);
    } else throw Error('NONREGULAR_FILE_REFUSED:' + rel);
  }
  for (const rel of plan.snapshot_roots) await visit(rel);
  const rootFiles = new Set(plan.root_files);
  for (const entry of await fs.readdir(root, {withFileTypes:true})) if (entry.isFile() && plan.root_code_extensions.includes(path.extname(entry.name))) rootFiles.add(entry.name);
  for (const rel of [...rootFiles].sort()) await visit(rel);
  paths.sort();
  if (new Set(paths.map(x=>x.toLowerCase())).size !== paths.length || paths.length > plan.max_files) throw Error('PATH_COLLISION_OR_COUNT_BOUND');
  for (const [rel] of Object.entries(plan.preserved_test_files)) if (!paths.includes(rel)) throw Error('REQUIRED_SYSTEM_INPUT_MISSING');
  return {schema:1, kind:'PATH_INVENTORY_ONLY_NOT_SOURCE_FREEZE', paths, inventory_sha256:sha(canonical(paths)), excluded};
}
export async function seal({repository, planPath, authorizationPath, outputDirectory}) {
  const root = await fs.realpath(repository), planBytes = await fs.readFile(planPath), plan = JSON.parse(planBytes);
  const authBytes = await fs.readFile(authorizationPath), auth = JSON.parse(authBytes), first = await inventory(root, plan);
  validateAuthorization(auth, plan, first.inventory_sha256);
  if (sha(planBytes) !== auth.plan_sha256) throw Error('PLAN_HASH_MISMATCH');
  const toolPaths = {driver_sha256:'scripts/reality/source10_driver.py', worker_sha256:'scripts/reality/source10_worker.py', snapshot_tool_sha256:'scripts/reality/source10_snapshot.mjs', probe_sha256:'scripts/reality/infrastructure_probe.py'};
  for (const [key, rel] of Object.entries(toolPaths)) if (sha(await fs.readFile(path.join(root,rel))) !== auth[key]) throw Error('TOOL_HASH_MISMATCH:' + rel);
  const coordination = {};
  for (const [id, p] of Object.entries(auth.prerequisites)) {
    const bytes = await fs.readFile(path.join(root, safeRelative(p.receipt_path)));
    if (sha(bytes) !== p.receipt_sha256) throw Error('PREREQUISITE_RECEIPT_CHANGED:' + id);
    coordination[id] = {path:p.receipt_path, sha256:sha(bytes), bytes:bytes.toString('base64')};
  }
  const files = {}, hashes = {}; let total = 0;
  for (const rel of first.paths) {
    const full = path.join(root,rel), before = await fs.lstat(full);
    if (!before.isFile() || before.isSymbolicLink()) throw Error('INPUT_TYPE_CHANGED:' + rel);
    const bytes = await fs.readFile(full), after = await fs.lstat(full);
    if (before.size !== after.size || before.mtimeMs !== after.mtimeMs || before.ino !== after.ino || bytes.length !== before.size || bytes.length > plan.max_file_bytes) throw Error('INPUT_CHANGED_DURING_FREEZE:' + rel);
    total += bytes.length; if (total > plan.max_total_bytes) throw Error('SNAPSHOT_SIZE_BOUND');
    hashes[rel] = sha(bytes); files[rel] = bytes.toString('base64');
  }
  const second = await inventory(root, plan);
  if (second.inventory_sha256 !== first.inventory_sha256) throw Error('INVENTORY_CHANGED_DURING_FREEZE');
  for (const [rel,h] of Object.entries(hashes)) if (sha(await fs.readFile(path.join(root,rel))) !== h) throw Error('SOURCE_CHANGED_DURING_FREEZE:' + rel);
  for (const [rel,h] of Object.entries(plan.preserved_test_files)) if (hashes[rel] !== h) throw Error('R25_TEST_BYTES_CHANGED:' + rel);
  const closure = sha(canonical(Object.entries(hashes).sort(([a],[b])=>a < b ? -1 : a > b ? 1 : 0)));
  const out = path.resolve(outputDirectory), allowed = path.resolve(root,'audit/reality/raw/source10');
  if (!out.startsWith(allowed + path.sep) || !/^source10-[A-Za-z0-9-]+$/.test(path.basename(out))) throw Error('OUTPUT_OUTSIDE_SOURCE10_SCOPE');
  const packet = {schema:1,kind:'SOURCE10_AUTHORIZED_SOURCE_PACKET',authorization_sha256:sha(authBytes),inventory_sha256:first.inventory_sha256,source_closure_sha256:closure,files};
  const compressed = zlib.gzipSync(Buffer.from(canonical(packet)),{level:9});
  const manifest = {schema:1,kind:packet.kind,authorization_sha256:sha(authBytes),inventory_sha256:first.inventory_sha256,source_closure_sha256:closure,archive_sha256:sha(compressed),source_file_count:first.paths.length,source_bytes:total,source_files:hashes,coordination,tool_hashes:Object.fromEntries(Object.keys(toolPaths).map(k=>[k,auth[k]])),recorded_at:new Date().toISOString()};
  await fs.mkdir(out,{recursive:false});
  for (const [name,bytes] of [['source10-packet.json.gz',compressed],['source10-manifest.json',canonical(manifest)],['authorization.json',authBytes],['inventory.json',canonical(first)],['source10-plan.json',planBytes]]) await fs.writeFile(path.join(out,name),bytes,{flag:'wx'});
  return {output_directory:out,archive_sha256:manifest.archive_sha256,source_closure_sha256:closure,files:first.paths.length,bytes:total,authorization_sha256:manifest.authorization_sha256};
}
