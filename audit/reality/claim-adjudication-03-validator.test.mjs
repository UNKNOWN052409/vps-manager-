import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import { bindRange, validateStructure, validateReport, validateFiles, sha256, FROZEN02 } from './claim-adjudication-03-validator.mjs';

const root = fileURLToPath(new URL('../../', import.meta.url));
const reportPath = 'audit/reality/claim-adjudication-03.json';
const reportBytes = await readFile(path.join(root, reportPath));
const report = JSON.parse(reportBytes.toString('utf8'));
const parentBytes = await readFile(path.join(root, report.parent.path));
const cached = new Map();
const source = async relative => {
  if (!cached.has(relative)) cached.set(relative, await readFile(path.join(root, relative)));
  return cached.get(relative);
};
const supplement = value => value.records.find(r => r.id === 'candidate-000724').current_provenance_supplement;
const drift = value => value.records.find(r => r.id === 'candidate-000438').current_provenance_supplement;
const mutate = fn => { const value = structuredClone(report); fn(value); return value; };
const rejectStructure = (name, fn, pattern) => test(name, () => assert.throws(() => validateStructure(mutate(fn), parentBytes), pattern));

test('actual report validates all82 repairs, source08 artifacts, frozen history and toolchain', async () => {
  const result = await validateFiles(root);
  assert.equal(result.parent_sha256, FROZEN02);
  assert.equal(result.report_sha256, sha256(reportBytes));
  assert.equal(result.lexical_candidates, 933);
  assert.equal(result.inherited_02_strict_accepted, 851);
  assert.equal(result.original70_rebound_and_reaffirmed, 70);
  assert.equal(result.post07_drift_rebound_and_reaffirmed, 0);
  assert.equal(result.post08_drift_rebound_and_reaffirmed, 12);
  assert.equal(result.source08_affected_records_reread, 15);
  assert.equal(result.source08_packet_files_digest_verified, 761);
  assert.equal(result.source08_actual_artifact_captures_verified, 3);
  assert.equal(result.prior03_lossless_history_verified, true);
  assert.equal(result.current_evidence_records_rebound, 225);
  assert.equal(result.current_anchor_proofs, 82);
  assert.equal(result.aggregate_accepted_provenance, 933);
  assert.equal(result.remaining_provenance_rejected, 0);
  assert.equal(result.reported_status_counts.UNKNOWN, 202);
  assert.equal(result.unreviewed, 0);
  assert.equal(result.frozen_reference_files_verified, 13);
  assert.equal(result.canonical_input_anchor_refs_verified, 933);
  assert.equal(result.whole_source_audit_complete, false);
  assert.equal(result.semantic_judgments_validated_by_machine, false);
  assert.equal(result.product_runtime_tests_run, false);
  console.log('CLAIM03_VALIDATION_RESULT ' + JSON.stringify(result));
});

test('CRLF, UTF-8, selected terminators, bare CR and byte offsets have an explicit encoding', () => {
  const bytes = Buffer.from([239,187,191,65,13,10,32,206,178,32,13,10,90,13,81]);
  const range = bindRange(bytes, 'fixture.txt', 2, 3);
  assert.equal(range.raw_byte_start, 6);
  assert.equal(range.raw_byte_end_exclusive, 15);
  assert.deepEqual(Buffer.from(range.raw_bytes_base64, 'base64'), bytes.subarray(6));
  assert.equal(range.canonical_text, ' β \nZ\rQ');
  assert.equal(range.raw_range_bytes, 9);
  assert.equal(range.canonical_range_bytes, 8);
  assert.equal(range.final_selected_line_terminated, false);
  assert.equal(bindRange(bytes, 'fixture.txt', 1, 1).canonical_text, '\uFEFFA\n');
});

test('EOF without LF preserves trailing whitespace and never invents a terminator', () => {
  const range = bindRange(Buffer.from('first\n last '), 'fixture.txt', 2, 2);
  assert.equal(range.canonical_text, ' last ');
  assert.equal(range.final_selected_line_terminated, false);
  assert.equal(range.canonical_range_bytes, 6);
});

test('a trailing LF is included and does not create a phantom physical line', () => {
  assert.equal(bindRange(Buffer.from('a\n'), 'fixture.txt', 1, 1).canonical_text, 'a\n');
  assert.throws(() => bindRange(Buffer.from('a\n'), 'fixture.txt', 2, 2), /physical source lines/);
  assert.equal(bindRange(Buffer.from('a\n\n'), 'fixture.txt', 2, 2).canonical_text, '\n');
  assert.throws(() => bindRange(Buffer.alloc(0), 'fixture.txt', 1, 1), /physical source lines/);
});

test('invalid UTF-8 and fractional/reversed ranges are rejected', () => {
  assert.throws(() => bindRange(Buffer.from([255,10]), 'fixture.txt', 1, 1), /encoded data|encoding|UTF-8/i);
  assert.throws(() => bindRange(Buffer.from('a\nb'), 'fixture.txt', 1.5, 2), /invalid line range/);
  assert.throws(() => bindRange(Buffer.from('a\nb'), 'fixture.txt', 2, 1), /invalid line range/);
});

rejectStructure('altered literal current anchor is rejected', r => { supplement(r).current_anchor.raw_canonical_line += ' changed'; }, /altered current anchor/);
rejectStructure('altered candidate anchor hash is rejected', r => { r.records[723].candidate_text_sha256 = '0'.repeat(64); }, /frozen candidate\/judgment changed/);
rejectStructure('altered canonical range hash is rejected', r => { r.current_range_bindings[0].canonical_range_sha256 = '0'.repeat(64); }, /canonical newline-inclusive hash/);
rejectStructure('altered raw range hash is rejected', r => { r.current_range_bindings[0].raw_range_sha256 = '0'.repeat(64); }, /raw range bytes\/hash/);
rejectStructure('wrong byte offsets are rejected', r => { r.current_range_bindings[0].raw_byte_end_exclusive++; }, /raw range bytes\/hash|invalid raw byte/);
rejectStructure('missing current anchor proof is rejected', r => { supplement(r).current_anchor = null; }, /anchor proof/);
rejectStructure('missing current proof references are rejected', r => { supplement(r).range_binding_ids = []; }, /current proof/);
rejectStructure('no current evidence is rejected', r => { r.current_range_bindings = []; }, /no current evidence/);
rejectStructure('missing authored reaffirmation is rejected', r => { supplement(r).reaffirmation = null; }, /authored reaffirmation/);
rejectStructure('a machine semantic inference cannot stand in for reaffirmation', r => { supplement(r).reaffirmation.is_machine_semantic_inference = true; }, /authored reaffirmation/);
rejectStructure('UNKNOWN cannot be rewritten as UNREVIEWED', r => { supplement(r).current_accepted_status = 'UNREVIEWED'; }, /acceptance\/class/);
rejectStructure('a runtime PASS cannot be inferred from a historical report', r => { supplement(r).runtime_verified = true; }, /runtime promotion/);
rejectStructure('legacy failed hash cannot be silently replaced with a new digest', r => { supplement(r).evidence_rebindings[0].legacy_evidence.expected_normalized_range_sha256 = '0'.repeat(64); }, /legacy digest or rejection/);
rejectStructure('legacy rejection history remains immutable', r => { r.preserved_02.provenance_rejected_candidate_ids.pop(); }, /metadata or rejection history/);
rejectStructure('prior record reference digest cannot be altered', r => { supplement(r).prior_02_record_ref.record_json_sha256 = '0'.repeat(64); }, /prior rejection reference/);
rejectStructure('a missing evidence rebind cannot be accepted', r => { supplement(r).evidence_rebindings.pop(); }, /evidence coverage/);
rejectStructure('altered heading context is rejected', r => { supplement(r).context_heading_proofs[0].current_raw_heading += ' changed'; }, /altered heading context/);
rejectStructure('duplicate candidate cannot keep the denominator', r => { r.records[1] = structuredClone(r.records[0]); }, /duplicate, reordered/);
rejectStructure('silent line relocation is rejected', r => { supplement(r).evidence_rebindings[0].mapping.current_range[0]++; }, /mapped current range/);
rejectStructure('post08 acceptance without confirmed freeze is rejected', r => { r.final08_freeze.status = 'WAITING_NEW_FREEZE'; }, /confirmed freeze/);
rejectStructure('a substituted Sentry freeze is rejected', r => { r.final07_freeze.sentry_source.sha256 = '0'.repeat(64); }, /frozen Sentry source/);
rejectStructure('heartbeat PASS cannot erase seven execution failures', r => { r.final07_freeze.user_reported_execution.execution_checks_failed = 0; }, /execution results/);
rejectStructure('unfrozen Python lane cannot be marked accepted', r => { r.final07_freeze.elastic_python_lane = 'ACCEPTED'; }, /unfrozen Python/);
rejectStructure('whole-source audit completion cannot be inferred', r => { r.whole_audit_complete = true; }, /unsupported audit/);
rejectStructure('drift acceptance needs the source08 frozen reread phase', r => { drift(r).phase = 'ORIGINAL70_BOUNDED_REREAD'; }, /confirmed freeze/);

const rejectRead = (name, choose, replacement, pattern) => test(name, async () => {
  const target = choose(report);
  const read = async p => p === target ? replacement(Buffer.from(await source(p))) : source(p);
  await assert.rejects(() => validateReport(report, parentBytes, read), pattern);
});
rejectRead('altered live source bytes fail even if every stored range/hash is self-consistent', r => r.current_range_bindings[0].path, b => Buffer.concat([b, Buffer.from('\nchanged\n')]), /current source mismatch/);
rejectRead('frozen worker/reference file drift is rejected', () => 'audit/reality/workers/claim-review-4.json', b => Buffer.concat([b, Buffer.from(' ')]), /frozen reference file digest/);
test('altered captured source08 archive bytes are rejected', async () => {
  const value = mutate(r => { const a=r.final08_freeze.artifacts.find(a=>a.role==='SOURCE_PACKET_ZLIB'); const b=Buffer.from(a.raw_bytes_base64,'base64');b[20]^=1;a.raw_bytes_base64=b.toString('base64'); });
  await assert.rejects(() => validateReport(value,parentBytes,source), /source08 actual artifact bytes\/hash/);
});
rejectRead('changed frozen validator is rejected', r => r.toolchain.find(f => f.path.endsWith('-validator.mjs')).path, b => Buffer.concat([b, Buffer.from('\n')]), /frozen validator\/test digest/);
test('missing current source evidence fails closed', async () => {
  const current = new Set(report.current_snapshot.files.map(f => f.path));
  await assert.rejects(() => validateReport(report, parentBytes, async p => {
    if (current.has(p)) throw new Error('NO_CURRENT_EVIDENCE_FIXTURE');
    return source(p);
  }), /NO_CURRENT_EVIDENCE_FIXTURE/);
});
test('no current evidence reader fails closed', async () => {
  await assert.rejects(() => validateReport(report, parentBytes, null), /no current evidence reader/);
});
test('altering frozen02 bytes fails before acceptance', () => {
  assert.throws(() => validateStructure(report, Buffer.concat([parentBytes, Buffer.from(' ')])), /parent byte hash/);
});

rejectStructure('prior03 exact history cannot be overwritten', r => { r.provenance_history.prior_03.sha256 = '0'.repeat(64); }, /prior03 history reference/);
rejectStructure('source08 closure cannot be promoted to runtime proof', r => { r.final08_freeze.runtime_proof_inferred = true; }, /closure promoted to runtime/);
rejectStructure('the source08 affected15 reread scope cannot be omitted', r => { r.final08_freeze.affected_reread_candidate_ids.pop(); }, /affected reread IDs/);
rejectStructure('the later07 seven-failure receipt cannot be erased', r => { r.final07_freeze.later_execution_context.checks.FAIL = 0; }, /failure counts/);
rejectStructure('a prior07 reread cannot stand in for a new08 reaffirmation', r => { drift(r).reaffirmation.source_freeze = 'APPLICATION_SOURCE_07'; }, /explicit authored reread/);
rejectStructure('a declared source08 archive hash cannot replace its actual artifact', r => { r.final08_freeze.archive_sha256 = '0'.repeat(64); }, /frozen artifact claims/);
test('a missing actual source08 packet fails closed', async () => {
  const value = mutate(r => { r.final08_freeze.artifacts = r.final08_freeze.artifacts.filter(a=>a.role!=='SOURCE_PACKET_ZLIB'); });
  await assert.rejects(() => validateReport(value,parentBytes,source), /actual08 artifact captures/);
});
test('altered captured formatter oracle bytes are rejected', async () => {
  const value = mutate(r => { const a=r.final08_freeze.artifacts.find(a=>a.role==='FORMAT_ORACLE'); a.raw_bytes_base64=Buffer.concat([Buffer.from(a.raw_bytes_base64,'base64'),Buffer.from(' ')]).toString('base64'); });
  await assert.rejects(() => validateReport(value,parentBytes,source), /source08 actual artifact bytes/);
});
