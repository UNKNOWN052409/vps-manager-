// Read-only provenance validator. Never runs builds, tests, commands, or semantic inference.
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import path from 'node:path';

export const FORMAT = 'UTF8_LF_TERMINATORS_INCLUDED_V1';
export const FROZEN02 = '03f117c6f80e38b5d485712d1589c9ce2c88202565b9c107add4823744f92250';
export const sha256 = value => createHash('sha256').update(value).digest('hex');
const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
const fail = message => { throw new Error(message); };

export function bindRange(value, sourcePath, startLine, endLine) {
  const bytes = Buffer.from(value);
  if (!Number.isSafeInteger(startLine) || !Number.isSafeInteger(endLine) || startLine < 1 || endLine < startLine) fail('invalid line range');
  const starts = [], ends = [];
  let start = 0;
  for (let i = 0; i < bytes.length; i++) {
    if (bytes[i] !== 10) continue;
    starts.push(start); ends.push(i + 1); start = i + 1;
  }
  if (start < bytes.length) { starts.push(start); ends.push(bytes.length); }
  if (endLine > starts.length) fail('range exceeds physical source lines');
  const lo = starts[startLine - 1], hi = ends[endLine - 1];
  const raw = bytes.subarray(lo, hi);
  const decoded = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(raw);
  // Convert CRLF terminators only. Preserve BOM, bare CR, whitespace and EOF.
  // The last selected LF is included when present. Never invent an EOF newline.
  const canonicalText = decoded.replace(/\r\n/g, '\n');
  const canonical = Buffer.from(canonicalText, 'utf8');
  return {
    format: FORMAT, path: sourcePath, start_line: startLine, end_line: endLine,
    source_sha256: sha256(bytes), source_bytes: bytes.length,
    raw_byte_start: lo, raw_byte_end_exclusive: hi,
    raw_range_bytes: raw.length, raw_range_sha256: sha256(raw),
    raw_bytes_base64: raw.toString('base64'),
    canonical_range_bytes: canonical.length, canonical_range_sha256: sha256(canonical),
    canonical_text: canonicalText,
    final_selected_line_terminated: raw.length > 0 && raw[raw.length - 1] === 10
  };
}


import { isDeepStrictEqual } from 'node:util';
import { fileURLToPath } from 'node:url';
import { inflateSync } from 'node:zlib';

export const APP07_RECEIPT_SHA = 'bca7ee17bd543361cfb0cce1908c3e8ce453f608b98946c2b13035e9f24ab205';
export const SENTRY07_SHA = 'fd6a162c982480056d820ea1c59e7ef2f761eaeecbbc9763f9191b38e852928b';
export const SENTRY08_SHA = '9057ca7aa8b0aee0dff021539093841b4b10431fa4552ba60effbf86276ef8c0';
export const PACKET08_SHA = '79e85ff118b59f0a7752babe17021f814715c98c527d09519f78f4541df09022';
export const ORACLE08_SHA = '71070fbc0adef200e5f44e0eb352d83aaee2ac5816771d022bda680b59e964d4';
export const RECEIPT08_SHA = '84879084a001883c0ae75bb9bfebb742be0b8623cc66f7daa9825161faed8a6b';
export const PRIOR03_SHA = 'a8349a1c6e3a698c25b688ceb8f9b60ff3198d9932e7a2281c2bc08dcb72363d';
export const FREEZE_CONFIRMATION = 'archiveba5890a5f2cc8b212b6006314a19f76fae8bc1b214a96cd9e897b6a9ac4697fd';
const equal = (a, b, message) => { if (!isDeepStrictEqual(a, b)) fail(message); };
const requireValue = (condition, message) => { if (!condition) fail(message); };
const stripLF = text => text.endsWith('\n') ? text.slice(0, -1) : text;
const jsonHash = value => sha256(JSON.stringify(value));
const ORIGINAL = 'ORIGINAL4_UNREPRODUCIBLE_REQUIRED_RANGE_DIGEST';
const DRIFT = 'CONCURRENT_CURRENT_SOURCE_SNAPSHOT_DRIFT';
const CLASSES = ['NONASSERTIVE', 'HISTORICAL_NOT_REPRODUCED', 'CONTRADICTED_BY_SOURCE', 'TEST_SUPPORTED_WITHIN_SCOPE', 'UNKNOWN'];
const unique = values => new Set(values).size === values.length;
const physicalLines = bytes => {
  let count = 0;
  for (const x of bytes) if (x === 10) count++;
  return count + (bytes.length && bytes.at(-1) !== 10 ? 1 : 0);
};
const safeRelative = relative => {
  requireValue(typeof relative === 'string' && relative.length > 0 && !path.isAbsolute(relative) && !relative.includes('\\') && !relative.includes(':') && !relative.split('/').some(x => !x || x === '.' || x === '..'), 'unsafe relative path');
  return relative;
};
export const resolvePointer = (value, pointer) => {
  requireValue(typeof pointer === 'string' && pointer.startsWith('/'), 'invalid JSON pointer');
  let found = value;
  for (const key of pointer.slice(1).split('/').map(s => s.replace(/~1/g, '/').replace(/~0/g, '~'))) {
    requireValue(found !== null && typeof found === 'object' && Object.hasOwn(found, key), 'missing JSON pointer: ' + pointer);
    found = found[key];
  }
  return found;
};

function inspectStructure(report, parentBytes) {
  requireValue(report && typeof report === 'object', 'report absent');
  const parent = JSON.parse(Buffer.from(parentBytes).toString('utf8'));
  requireValue(sha256(parentBytes) === FROZEN02 && report.parent?.sha256 === FROZEN02, 'parent byte hash mismatch or unexpected frozen 02');
  requireValue(report.parent.path === 'audit/reality/claim-adjudication-02.json' && report.parent.bytes === parentBytes.length, 'parent reference mismatch');
  const { records: ignoredRecords, ...parentMetadata } = parent;
  equal(report.preserved_02, parentMetadata, 'frozen 02 metadata or rejection history changed');
  requireValue(report.schema_version === 3 && report.artifact === 'claim-adjudication-03', 'invalid claim03 schema');
  requireValue(report.whole_audit_complete === false && report.semantic_autoaccept === false && report.runtime_verified === false, 'unsupported audit, semantic or runtime promotion');
  requireValue(report.exact_lexical_denominator === 933 && report.records?.length === 933 && parent.records.length === 933, '933 denominator mismatch');
  requireValue(report.range_encoding?.format === FORMAT, 'range encoding mismatch');
  requireValue(report.range_encoding.newline_policy === 'CRLF_TO_LF_ONLY_PRESERVE_SELECTED_TERMINATORS_BOM_BARE_CR_WHITESPACE_AND_EOF', 'newline policy mismatch');
  equal(report.target_candidate_ids, parent.provenance_rejected_candidate_ids, '82 exact target IDs mismatch');
  const targetIDs = new Set(parent.provenance_rejected_candidate_ids);
  requireValue(targetIDs.size === 82, '82 target denominator mismatch');
  const groups = new Map(parent.provenance_rejection_groups.flatMap(g => g.candidate_ids.map(id => [id, g.kind])));
  const evidence = new Map(parent.evidence_validation.map((e, i) => [e.id, { e, i }]));
  const bindings = new Map();
  const rangeKeys = new Set();
  requireValue(Array.isArray(report.current_range_bindings) && report.current_range_bindings.length > 0, 'no current evidence');
  for (const b of report.current_range_bindings) {
    requireValue(typeof b.id === 'string' && !bindings.has(b.id), 'duplicate range binding');
    safeRelative(b.path);
    const rangeKey = b.path + ':' + b.start_line + ':' + b.end_line;
    requireValue(!rangeKeys.has(rangeKey), 'duplicate physical current range'); rangeKeys.add(rangeKey);
    requireValue(b.format === FORMAT && Number.isSafeInteger(b.start_line) && Number.isSafeInteger(b.end_line) && b.start_line >= 1 && b.end_line >= b.start_line, 'invalid current range');
    requireValue(Number.isSafeInteger(b.raw_byte_start) && b.raw_byte_start >= 0 && Number.isSafeInteger(b.raw_byte_end_exclusive) && b.raw_byte_end_exclusive > b.raw_byte_start && b.raw_byte_end_exclusive <= b.source_bytes, 'invalid raw byte offsets');
    const raw = Buffer.from(b.raw_bytes_base64, 'base64');
    requireValue(raw.toString('base64') === b.raw_bytes_base64 && raw.length === b.raw_range_bytes && b.raw_range_bytes === b.raw_byte_end_exclusive - b.raw_byte_start && sha256(raw) === b.raw_range_sha256, 'raw range bytes/hash mismatch');
    const text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(raw).replace(/\r\n/g, '\n');
    requireValue(text === b.canonical_text && Buffer.byteLength(text, 'utf8') === b.canonical_range_bytes && sha256(Buffer.from(text, 'utf8')) === b.canonical_range_sha256, 'canonical newline-inclusive hash mismatch');
    requireValue(b.final_selected_line_terminated === (raw.at(-1) === 10), 'newline termination flag mismatch');
    requireValue(Array.isArray(b.prior_evidence_ids) && unique(b.prior_evidence_ids), 'duplicate or missing legacy evidence IDs');
    for (const id of b.prior_evidence_ids) requireValue(evidence.has(id) && targetIDs.has(evidence.get(id).e.candidate_id) && evidence.get(id).e.path === b.path, 'unscoped or wrong-file rebind');
    bindings.set(b.id, b);
  }
  const used = new Set(), coveredEvidence = new Map(), supplements = [];
  let original = 0, drift = 0, eofCorrections = 0, relocated = 0, headingCount = 0;
  const checkedIDs = new Set();
  for (let i = 0; i < parent.records.length; i++) {
    const old = parent.records[i], record = report.records[i];
    requireValue(record?.id === old.id && !checkedIDs.has(record.id), 'duplicate, reordered or unknown candidate'); checkedIDs.add(record.id);
    equal(Object.keys(record).sort(), [...Object.keys(old), 'current_provenance_supplement'].sort(), 'unexpected record fields');
    for (const key of Object.keys(old)) equal(record[key], old[key], 'frozen candidate/judgment changed: ' + old.id + '/' + key);
    requireValue(old.candidate_text_sha256 === sha256(Buffer.from(old.candidate.text, 'utf8')), 'frozen candidate text hash mismatch');
    const s = record.current_provenance_supplement;
    if (!targetIDs.has(old.id)) { requireValue(s === null, 'unscoped supplement'); continue; }
    requireValue(s && s.candidate_id === old.id && s.target_group === groups.get(old.id), 'target group mismatch');
    equal(s.prior_02_record_ref, { path: report.parent.path, sha256: FROZEN02, json_pointer: '/records/' + i, record_json_sha256: jsonHash(old) }, 'prior rejection reference mismatch');
    requireValue(s.reported_status_preserved === old.adjudication.reported_status && s.reported_rationale_preserved === old.adjudication.rationale, 'silent authored judgment substitution');
    requireValue(s.decision === 'ACCEPTED_CURRENT_BOUNDED_PROVENANCE' && s.current_accepted_status === old.adjudication.reported_status && CLASSES.includes(s.current_accepted_status), 'invalid current acceptance/class');
    requireValue(s.review_state === 'REVIEWED' && s.runtime_verified === false && s.historical_pass_is_current_proof === false, 'unsupported runtime promotion or UNREVIEWED conflation');
    if (s.target_group === ORIGINAL) { requireValue(s.phase === 'ORIGINAL70_BOUNDED_REREAD', 'invalid original70 phase'); original++; }
    else if (s.target_group === DRIFT) { requireValue(s.phase === 'POST08_FROZEN_REREAD' && report.final08_freeze?.status === 'CONFIRMED_EXACT_ARTIFACTS_CHECKED', '12 drift records require confirmed freeze and08 reread'); drift++; }
    else fail('unexpected target group');
    requireValue(Array.isArray(s.range_binding_ids) && s.range_binding_ids.length > 0 && unique(s.range_binding_ids), 'missing or duplicate current proof');
    for (const id of s.range_binding_ids) { requireValue(bindings.has(id), 'dangling current range reference'); used.add(id); }
    const reaffirm = s.reaffirmation;
    requireValue(reaffirm?.author === 'CURRENT_AGENT_BOUNDED_REREAD' && reaffirm.is_machine_semantic_inference === false && reaffirm.retained_class === old.adjudication.reported_status, 'explicit authored reaffirmation absent');
    requireValue(typeof reaffirm.current_scope_rationale === 'string' && reaffirm.current_scope_rationale.trim().length >= 40 && Array.isArray(reaffirm.corrections), 'explicit authored reaffirmation absent');
    requireValue(reaffirm.current_scope_rationale_sha256 === sha256(Buffer.from(reaffirm.current_scope_rationale, 'utf8')), 'reaffirmation digest mismatch');
    equal(reaffirm.proof_binding_ids, s.range_binding_ids, 'reaffirmation proof coverage mismatch');
    const anchor = s.current_anchor, ab = bindings.get(anchor?.binding_id);
    requireValue(ab && s.range_binding_ids.includes(ab.id) && ab.path === old.candidate.path && ab.start_line === ab.end_line, 'missing or wrong current anchor proof');
    const actualLine = stripLF(ab.canonical_text);
    requireValue(anchor.raw_canonical_line === actualLine && anchor.input_text_sha256 === old.candidate_text_sha256, 'altered current anchor');
    if (anchor.extraction === 'IDENTITY') requireValue(actualLine === old.candidate.text, 'current anchor identity mismatch');
    else if (anchor.extraction === 'EXPLICIT_ECMASCRIPT_TRIM') requireValue(actualLine.trim() === old.candidate.text && actualLine !== old.candidate.text, 'current anchor extraction mismatch');
    else fail('unrecorded anchor extraction');
    requireValue(anchor.legacy_line === old.candidate.line && anchor.current_line === ab.start_line, 'anchor location mismatch');
    if (s.target_group === ORIGINAL) requireValue(anchor.current_line === anchor.legacy_line, 'original70 anchor relocated without authority');
    requireValue(Array.isArray(s.evidence_rebindings), 'missing evidence rebindings');
    equal(s.evidence_rebindings.map(x => x.legacy_evidence.id), old.adjudication.evidence_validation_ids, 'cited evidence coverage mismatch');
    for (const reb of s.evidence_rebindings) {
      const item = evidence.get(reb.legacy_evidence.id); requireValue(item && item.e.candidate_id === old.id, 'wrong candidate evidence');
      equal(reb.legacy_evidence, item.e, 'legacy digest or rejection silently reinterpreted');
      equal(reb.prior_02_evidence_ref, { path: report.parent.path, sha256: FROZEN02, json_pointer: '/evidence_validation/' + item.i, record_json_sha256: jsonHash(item.e) }, 'legacy evidence reference digest mismatch');
      requireValue(reb.legacy_digest_revalidated === false && reb.relation === 'NEW_CURRENT_OBSERVATION_NOT_REVALIDATION_OF_OLD_DIGEST', 'legacy hash reinterpretation');
      const b = bindings.get(reb.binding_id);
      requireValue(b && s.range_binding_ids.includes(b.id) && b.path === item.e.path && b.prior_evidence_ids.includes(item.e.id), 'missing current evidence proof');
      requireValue(!coveredEvidence.has(item.e.id), 'duplicate evidence coverage'); coveredEvidence.set(item.e.id, b.id);
      const m = reb.mapping;
      equal(m.legacy_range, [item.e.line_start, item.e.line_end], 'legacy cited range changed');
      equal(m.current_range, [b.start_line, b.end_line], 'mapped current range mismatch');
      if (m.method === 'NEW_CURRENT_OBSERVATION_AT_EXACT_CITED_LINE_NUMBERS') {
        equal(m.current_range, m.legacy_range, 'silent current line relocation');
      } else if (m.method === 'EXPLICIT_EOF_PHANTOM_LINE_CORRECTION') {
        requireValue(s.target_group === ORIGINAL && b.start_line === item.e.line_start && b.end_line === item.e.line_end - 1 && b.final_selected_line_terminated === true, 'invalid EOF correction'); eofCorrections++;
      } else if (m.method === 'EXPLICIT_POST08_LINE_RELOCATION_TO_EXACT_CURRENT_ANCHOR') {
        requireValue(s.target_group === DRIFT && b.path === 'sentry/cmd/agent/main.go' && m.reason.length > 20 && b.start_line <= ab.start_line && b.end_line >= ab.end_line && b.end_line - b.start_line === item.e.line_end - item.e.line_start, 'unjustified post08 line relocation'); relocated++;
      } else fail('unrecorded range mapping');
    }
    requireValue(Array.isArray(s.context_heading_proofs), 'missing heading context proof');
    for (const h of s.context_heading_proofs) {
      const b = bindings.get(h.binding_id);
      requireValue(b && s.range_binding_ids.includes(b.id) && b.path === old.candidate.path && b.start_line === h.frozen_heading.line && b.end_line === h.frozen_heading.line, 'wrong heading range proof');
      const rawHeading = stripLF(b.canonical_text), parsed = /^(#{1,6})\s+(.+?)\s*$/.exec(rawHeading);
      requireValue(h.current_raw_heading === rawHeading && parsed && parsed[1].length === h.frozen_heading.depth && parsed[2] === h.frozen_heading.text, 'altered heading context');
      headingCount++;
    }
    const semanticProof = new Set([anchor.binding_id, ...s.evidence_rebindings.map(x => x.binding_id), ...s.context_heading_proofs.map(x => x.binding_id)]);
    equal([...semanticProof].sort(), [...s.range_binding_ids].sort(), 'unused or missing candidate proof');
    supplements.push(s);
  }
  requireValue(original === 70 && drift === 12 && supplements.length === 82, '70/12 repair denominator mismatch');
  requireValue(used.size === bindings.size, 'unused current evidence binding');
  for (const b of bindings.values()) for (const id of b.prior_evidence_ids) requireValue(coveredEvidence.get(id) === b.id, 'legacy evidence coverage mismatch');
  const targetEvidenceCount = parent.evidence_validation.filter(e => targetIDs.has(e.candidate_id)).length;
  requireValue(coveredEvidence.size === targetEvidenceCount, 'target evidence denominator mismatch');
  const snapshots = report.current_snapshot?.files;
  requireValue(Array.isArray(snapshots) && unique(snapshots.map(f => f.path)) && report.current_snapshot.non_atomic_reads === true, 'invalid current snapshot inventory');
  equal([...new Set([...bindings.values()].map(b => b.path))].sort(), snapshots.map(f => f.path).sort(), 'current snapshot path coverage mismatch');
  for (const f of snapshots) {
    safeRelative(f.path);
    for (const b of bindings.values()) if (b.path === f.path) requireValue(f.sha256 === b.source_sha256 && f.bytes === b.source_bytes, 'inconsistent source snapshot digest');
  }
  const freeze = report.final07_freeze;
  requireValue(freeze?.status === 'CONFIRMED' && freeze.historical_only === true && freeze.current_acceptance === false && freeze.confirmation_source === 'EXPLICIT_USER_CURRENT_GO8_FREEZE_CONFIRMATION' && freeze.confirmation_id === FREEZE_CONFIRMATION, 'historical confirmed App07 freeze receipt absent');
  requireValue(freeze.receipt?.path === 'audit/reality/application-source-07.json' && freeze.receipt.sha256 === APP07_RECEIPT_SHA, 'historical App07 artifact reference mismatch');
  requireValue(freeze.sentry_source?.path === 'sentry/cmd/agent/main.go' && freeze.sentry_source.sha256 === SENTRY07_SHA, 'frozen Sentry source mismatch');
  const capture07 = Buffer.from(freeze.receipt_capture?.raw_bytes_base64 || '', 'base64');
  requireValue(freeze.receipt_capture?.encoding === 'BASE64' && capture07.length === freeze.receipt.bytes && sha256(capture07) === APP07_RECEIPT_SHA, 'historical App07 receipt capture mismatch');
  equal(JSON.parse(capture07.toString('utf8')), freeze.receipt_content, 'historical App07 receipt content changed');
  equal(freeze.user_reported_execution, { heartbeat: 'PASS', execution_checks_failed: 7, full_proof: false, independently_verified_by_claim03: false }, 'App07 execution results promoted or changed');
  const later07 = freeze.later_execution_context, later07Bytes = Buffer.from(later07?.raw_bytes_base64 || '', 'base64');
  requireValue(later07?.sha256 === '4cdf834ec7f9525461294da9fcd89ed4d7bd1923c2971aebbf5cb5439cbee0a4' && sha256(later07Bytes) === later07.sha256 && later07Bytes.length === later07.bytes && later07.independently_executed_by_claim03 === false, 'later07 failure receipt capture mismatch');
  const later07JSON = JSON.parse(later07Bytes.toString('utf8'));
  equal(later07.checks, later07JSON.validation.checks, 'later07 failure counts changed');
  requireValue(later07.checks.PASS === 14 && later07.checks.FAIL === 7 && later07.state === later07JSON.validation.state && later07.state === 'EXECUTED_APPLICATION_PROBE_FAILED', 'later07 failure receipt promoted');
  requireValue(freeze.elastic_python_lane === 'AWAITING_ITS_OWN_FREEZE_EXCLUDED_FROM_CLAIM03_ACCEPTANCE', 'unfrozen Python lane promoted');
  requireValue(!snapshots.some(f => f.path === 'scripts/reality/test_elastic_ssh.py'), 'unreviewed Python evidence accepted');
  const currentFreeze = report.final08_freeze;
  requireValue(currentFreeze?.status === 'CONFIRMED_EXACT_ARTIFACTS_CHECKED' && currentFreeze.confirmation_source === 'EXPLICIT_USER_SOURCE08_FREEZE_CONFIRMATION' && currentFreeze.confirmation_id === 'onlynilguardfrom07', 'confirmed08 freeze absent');
  requireValue(currentFreeze.archive_sha256 === PACKET08_SHA && currentFreeze.format_oracle_sha256 === ORACLE08_SHA && currentFreeze.source_count === 761 && currentFreeze.packet_entry_digests_checked === 761, 'source08 frozen artifact claims mismatch');
  const sentrySnapshot = snapshots.find(f => f.path === 'sentry/cmd/agent/main.go');
  requireValue(sentrySnapshot?.sha256 === SENTRY08_SHA && sentrySnapshot.bytes === 97554, 'current08 Sentry source mismatch');
  equal(currentFreeze.sentry_source, sentrySnapshot, 'current08 Sentry snapshot mismatch');
  requireValue(currentFreeze.runtime_proof_inferred === false && currentFreeze.validation_at_capture?.state === 'PENDING_ACTUAL_EXECUTION', 'source08 closure promoted to runtime proof');
  const prior03Ref = report.provenance_history?.prior_03;
  requireValue(prior03Ref?.path === 'audit/reality/claim-adjudication-03.json' && prior03Ref.sha256 === PRIOR03_SHA && prior03Ref.bytes === 7821223 && prior03Ref.encoding === 'ZLIB_BASE64' && prior03Ref.current_acceptance === false, 'prior03 history reference mismatch');
  const priorCompressed = Buffer.from(prior03Ref.raw_zlib_base64, 'base64');
  requireValue(priorCompressed.length === prior03Ref.compressed_bytes && priorCompressed.toString('base64') === prior03Ref.raw_zlib_base64, 'prior03 compressed history encoding mismatch');
  const prior03Bytes = inflateSync(priorCompressed, { maxOutputLength: 10000000 });
  requireValue(prior03Bytes.length === prior03Ref.bytes && sha256(prior03Bytes) === PRIOR03_SHA, 'prior03 history bytes/hash mismatch');
  const prior03 = JSON.parse(prior03Bytes.toString('utf8'));
  const affected15 = prior03.records.filter(r => r.current_provenance_supplement?.evidence_rebindings.some(e => e.legacy_evidence.path === 'sentry/cmd/agent/main.go')).map(r => r.id).sort();
  requireValue(affected15.length === 15, 'source08 affected15 denominator mismatch');
  equal(currentFreeze.affected_reread_candidate_ids, affected15, 'source08 affected reread IDs mismatch');
  for (const s of supplements) {
    const prior = prior03.records.find(r => r.id === s.candidate_id).current_provenance_supplement;
    if (!affected15.includes(s.candidate_id)) equal(s, prior, 'unaffected03 bounded reread changed');
    else requireValue(s.reaffirmation.source_freeze === 'APPLICATION_SOURCE_08' && s.reaffirmation.source_packet_sha256 === PACKET08_SHA && s.reaffirmation.current_scope_rationale !== prior.reaffirmation.current_scope_rationale, 'source08 explicit authored reread absent');
  }
  const driftHistory = report.provenance_history.live_source_drift_checkpoint;
  equal(driftHistory?.blocked_candidate_ids, parent.provenance_rejection_groups.find(g => g.kind === DRIFT).candidate_ids, 'temporary12 blocker history changed');
  equal(driftHistory.observed_sentry, sentrySnapshot, 'source drift history observation mismatch');
  const requiredTools = ['audit/reality/claim-adjudication-03-validator.mjs', 'audit/reality/claim-adjudication-03-validator.test.mjs'];
  requireValue(Array.isArray(report.toolchain) && report.toolchain.length === 2, 'frozen validator/test manifest missing');
  equal(report.toolchain.map(f => f.path).sort(), requiredTools.sort(), 'unexpected validator/test paths');
  for (const f of report.toolchain) requireValue(/^[a-f0-9]{64}$/.test(f.sha256) && Number.isSafeInteger(f.bytes) && f.bytes > 0, 'invalid toolchain digest');
  const statusCounts = Object.fromEntries(CLASSES.map(c => [c, parent.records.filter(r => r.adjudication.reported_status === c).length]));
  const counts = { lexical_candidates: 933, reported_finalized: 933, inherited_02_strict_accepted: 851, historical_02_provenance_rejected: 82, original70_rebound_and_reaffirmed: original, post07_drift_rebound_and_reaffirmed: 0, post08_drift_rebound_and_reaffirmed: drift, source08_affected_records_reread: 15, blocked_drift12: 0, newly_accepted_bounded_provenance: supplements.length, aggregate_accepted_provenance: 851 + supplements.length, remaining_provenance_rejected: 0, unreviewed: 0, reported_status_counts: statusCounts, current_evidence_records_rebound: coveredEvidence.size, current_anchor_proofs: supplements.length, context_heading_proofs: headingCount, current_range_bindings: bindings.size, current_source_paths: snapshots.length, explicit_eof_phantom_line_corrections: eofCorrections, explicit_post07_relocations: 0, explicit_post08_relocations: relocated };
  equal(report.mechanical_counts, counts, 'mechanical counts mismatch');
  return { parent, bindings, supplements, counts };
}

export function validateStructure(report, parentBytes) {
  return inspectStructure(report, parentBytes).counts;
}

export async function validateReport(report, parentBytes, readSource) {
  const { parent, bindings, supplements, counts } = inspectStructure(report, parentBytes);
  requireValue(typeof readSource === 'function', 'no current evidence reader');
  const cache = new Map();
  const load = async relative => {
    safeRelative(relative);
    if (!cache.has(relative)) cache.set(relative, Buffer.from(await readSource(relative)));
    return cache.get(relative);
  };
  const frozenJSON = new Map();
  for (const f of parent.input_and_report_manifest) {
    const bytes = await load(f.path);
    requireValue(bytes.length === f.bytes && sha256(bytes) === f.sha256, 'frozen reference file digest mismatch: ' + f.path);
    frozenJSON.set(f.path, JSON.parse(bytes.toString('utf8')));
  }
  let recordRefs = 0;
  const verifyRef = ref => {
    const value = frozenJSON.get(ref.path);
    requireValue(value && parent.input_and_report_manifest.some(f => f.path === ref.path && f.sha256 === ref.sha256), 'unmanifested frozen reference');
    requireValue(jsonHash(resolvePointer(value, ref.json_pointer)) === ref.record_json_sha256, 'frozen record reference digest mismatch');
    recordRefs++;
  };
  const walkRefs = node => {
    if (!node || typeof node !== 'object') return;
    if (node.path && node.sha256 && node.json_pointer && node.record_json_sha256) verifyRef(node);
    for (const value of Object.values(node)) if (value && typeof value === 'object') walkRefs(value);
  };
  for (const old of parent.records) {
    walkRefs(old);
    equal(resolvePointer(frozenJSON.get(old.input_record_ref.path), old.input_record_ref.json_pointer), old.candidate, 'canonical input anchor reference mismatch');
  }
  for (const e of parent.evidence_validation) {
    const source = parent.input_and_report_manifest.find(f => f.path === e.source_report_path);
    requireValue(source && source.sha256 === e.source_report_sha256, 'legacy evidence source reference mismatch');
    resolvePointer(frozenJSON.get(e.source_report_path), e.json_pointer);
  }
  for (const s of supplements) {
    const old = parent.records.find(r => r.id === s.candidate_id), ref = old.adjudication.source_record_ref;
    const worker = resolvePointer(frozenJSON.get(ref.path), ref.json_pointer);
    const headings = s.target_group === ORIGINAL ? worker.context.heading_ancestry : [];
    equal(s.context_heading_proofs.map(h => h.frozen_heading), headings, 'frozen heading ancestry coverage mismatch');
    for (let i = 0; i < headings.length; i++) {
      const h = s.context_heading_proofs[i];
      equal(h.frozen_heading_ref, { path: ref.path, sha256: ref.sha256, json_pointer: ref.json_pointer + '/context/heading_ancestry/' + i, record_json_sha256: jsonHash(headings[i]) }, 'heading reference mismatch');
      verifyRef(h.frozen_heading_ref);
    }
  }
  for (const b of bindings.values()) {
    const bytes = await load(b.path), expected = bindRange(bytes, b.path, b.start_line, b.end_line);
    for (const [key, value] of Object.entries(expected)) equal(b[key], value, 'current source mismatch: ' + b.id + '/' + key);
  }
  for (const s of supplements) for (const rebind of s.evidence_rebindings) if (rebind.mapping.method === 'EXPLICIT_EOF_PHANTOM_LINE_CORRECTION') {
    const b = bindings.get(rebind.binding_id), bytes = await load(b.path);
    requireValue(b.end_line === physicalLines(bytes) && bytes.at(-1) === 10, 'EOF correction does not match physical source EOF');
  }
  const freeze08 = report.final08_freeze;
  requireValue(Array.isArray(freeze08.artifacts) && freeze08.artifacts.length === 3, 'actual08 artifact captures absent');
  const expectedArtifacts = new Map([['RECEIPT', RECEIPT08_SHA], ['SOURCE_PACKET_ZLIB', PACKET08_SHA], ['FORMAT_ORACLE', ORACLE08_SHA]]), artifactBytes = new Map();
  for (const a of freeze08.artifacts) {
    const bytes = Buffer.from(a.raw_bytes_base64 || '', 'base64');
    requireValue(expectedArtifacts.get(a.role) === a.sha256 && !artifactBytes.has(a.role) && a.encoding === 'BASE64' && bytes.toString('base64') === a.raw_bytes_base64 && bytes.length === a.bytes && sha256(bytes) === a.sha256, 'source08 actual artifact bytes/hash mismatch: ' + a.role);
    requireValue(typeof a.original_path === 'string' && a.original_path.length > 20, 'actual artifact path absent');
    artifactBytes.set(a.role, bytes);
  }
  const receipt08 = JSON.parse(artifactBytes.get('RECEIPT').toString('utf8'));
  const oracle08 = JSON.parse(artifactBytes.get('FORMAT_ORACLE').toString('utf8'));
  const packet08 = JSON.parse(inflateSync(artifactBytes.get('SOURCE_PACKET_ZLIB'), { maxOutputLength: 100000000 }).toString('utf8'));
  equal(receipt08, freeze08.receipt_content, 'source08 receipt capture content changed');
  equal(receipt08.validation, freeze08.validation_at_capture, 'pending execution state changed');
  requireValue(receipt08.state === 'CLOSED_FOR_FRESH_BUILD_LIVE_AND_ELASTIC_VALIDATION' && receipt08.archive_sha256 === PACKET08_SHA && receipt08.format_oracle_sha256 === ORACLE08_SHA && receipt08.source_count === 761 && receipt08.bytes === artifactBytes.get('SOURCE_PACKET_ZLIB').length, 'source08 actual receipt claims mismatch');
  requireValue(oracle08.kind === 'INDEPENDENT_SOURCE08_FORMAT_ORACLE' && oracle08.archive_sha256 === PACKET08_SHA && oracle08.source_count === 761, 'source08 actual oracle claims mismatch');
  const packetPaths = Object.keys(packet08.files).sort();
  requireValue(packetPaths.length === 761, 'source08 actual packet count mismatch');
  equal(packetPaths, Object.keys(packet08.sha256).sort(), 'source08 packet path/hash map mismatch');
  equal(packetPaths, Object.keys(oracle08.final_source_sha256).sort(), 'source08 oracle path map mismatch');
  const decodedPacket = new Map();
  for (const p of packetPaths) {
    safeRelative(p);
    const bytes = Buffer.from(packet08.files[p], 'base64'), digest = sha256(bytes);
    requireValue(bytes.toString('base64') === packet08.files[p] && digest === packet08.sha256[p] && digest === oracle08.final_source_sha256[p], 'source08 per-file digest mismatch: ' + p);
    decodedPacket.set(p, bytes);
  }
  const citedPacketPaths = report.current_snapshot.files.filter(f => decodedPacket.has(f.path)).map(f => f.path);
  equal(citedPacketPaths, freeze08.verified_cited_packet_paths, 'source08 cited packet coverage mismatch');
  for (const p of citedPacketPaths) {
    const bytes = decodedPacket.get(p), live = await load(p);
    requireValue(bytes.equals(live), 'source08 cited live source differs from frozen packet: ' + p);
  }
  for (const b of bindings.values()) if (decodedPacket.has(b.path)) {
    const bound = bindRange(decodedPacket.get(b.path), b.path, b.start_line, b.end_line);
    for (const [key, value] of Object.entries(bound)) equal(b[key], value, 'source08 frozen exact range mismatch: ' + b.id + '/' + key);
  }
  for (const f of report.toolchain) {
    const bytes = await load(f.path);
    requireValue(bytes.length === f.bytes && sha256(bytes) === f.sha256, 'frozen validator/test digest mismatch: ' + f.path);
  }
  return { valid: true, ...counts, frozen_reference_files_verified: parent.input_and_report_manifest.length, frozen_record_ref_digests_verified: recordRefs, canonical_input_anchor_refs_verified: 933, inherited_baseline_anchor_records_preserved: 933, legacy_evidence_references_preserved_and_resolved: parent.evidence_validation.length, current_source_paths_checked: report.current_snapshot.files.length, source08_packet_files_digest_verified: 761, source08_cited_live_paths_verified: citedPacketPaths.length, source08_actual_artifact_captures_verified: 3, prior03_lossless_history_verified: true, semantic_judgments_validated_by_machine: false, product_runtime_tests_run: false, whole_source_audit_complete: false };
}

export async function validateFiles(repoRoot, reportPath = 'audit/reality/claim-adjudication-03.json') {
  const scoped = relative => path.join(repoRoot, safeRelative(relative));
  const reportBytes = await readFile(scoped(reportPath));
  const report = JSON.parse(reportBytes.toString('utf8'));
  const parentBytes = await readFile(scoped(report.parent.path));
  const result = await validateReport(report, parentBytes, relative => readFile(scoped(relative)));
  return { ...result, report_path: reportPath, report_sha256: sha256(reportBytes), report_bytes: reportBytes.length, parent_sha256: sha256(parentBytes), frozen_toolchain: report.toolchain };
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const repoRoot = process.argv[2] || fileURLToPath(new URL('../../', import.meta.url));
  try { console.log(JSON.stringify(await validateFiles(repoRoot), null, 2)); }
  catch (error) { console.error('claim03 validation FAILED: ' + error.message); process.exitCode = 1; }
}
