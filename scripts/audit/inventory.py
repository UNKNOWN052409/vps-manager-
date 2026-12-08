#!/usr/bin/env python3
"""Inventory repository agent text without modifying application files.

Python 3.9+, stdlib only. Defaults to filesystem/Git-index metadata;
--git opts into read-only Git subprocesses for authoritative ignore decisions.
Run this CLI through ms-offload under this repository's AGENTS.md policy.

Commands for the main task to offload (not executed by this audit):
  python3 scripts/audit/inventory.py --root .
  python3 scripts/audit/inventory.py --root . --check
  python3 scripts/audit/inventory.py --root . --git

Outputs have relative POSIX paths, sorted records, raw-byte SHA-256 hashes,
normalized LF block text, and no timestamps or host-specific absolute paths.
Existing reviews survive only when the document digest and block ID match.
Source evidence is rehashed; stale reviews are never silently certified.
"""
import argparse
from collections import Counter
import fnmatch
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import struct
import subprocess
import sys

SCHEMA = 1
SKIP_DIRS = {".git", "node_modules", ".venv", "venv", "__pycache__"}
DOT_RULES = {".cursorrules", ".windsurfrules", ".clinerules", ".roorules",
             ".rules", ".aider.conf.yml", ".aider.conf.yaml", ".aiderignore",
             ".roomodes", ".goosehints", ".gooseignore", ".junieignore"}
EDITOR_DIR = re.compile(r"(?:^|/)\.(?:cursor|windsurf|cline|roo|kilocode|continue)/rules/")
LIST = re.compile(r"^\s*(?:[-*+]\s+|\d+[.)]\s+|□\s*)")
STRUCTURAL = re.compile(r"^(?:#{1,6}\s|\s*[-=*_]{3,}\s*$|\s*[═╔╗╚╝─]{3,}\s*$)")
CATEGORIES = ("restates-code", "mechanically-enforceable", "irreducible-judgment")


def digest(data):
    return hashlib.sha256(data).hexdigest()


def encode_json(value):
    return json.dumps(value, ensure_ascii=False, indent=2, sort_keys=True) + "\n"


def candidate(name):
    base = PurePosixPath(name).name
    return (PurePosixPath(base).suffix.lower() in {".md", ".mdc", ".rst"}
            or base.lower() in DOT_RULES or bool(EDITOR_DIR.search(name))
            or "/.clinerules/" in "/" + name)


def discover(root):
    files, markers, omitted, errors = [], [], [], []
    def walk(directory, relative=""):
        try:
            entries = sorted(os.scandir(directory), key=lambda e: e.name)
        except OSError as error:
            errors.append({"path": relative, "error": type(error).__name__})
            return
        for entry in entries:
            name = (relative + "/" if relative else "") + entry.name
            if entry.is_symlink():
                omitted.append({"path": name, "reason": "symlink-not-followed"})
            elif entry.name == ".git":
                markers.append({"path": name, "kind": "directory" if entry.is_dir() else "file"})
            elif entry.is_dir(follow_symlinks=False):
                if entry.name in SKIP_DIRS:
                    omitted.append({"path": name, "reason": "dependency-or-interpreter-cache"})
                else:
                    walk(Path(entry.path), name)
            elif entry.is_file(follow_symlinks=False):
                files.append(name)
    walk(root)
    return sorted(files), sorted(markers, key=lambda x: x["path"]), sorted(omitted, key=lambda x: x["path"]), errors


def git_directory(root):
    marker = root / ".git"
    if marker.is_dir():
        return marker
    value = marker.read_text(encoding="utf-8-sig").strip()
    if not value.startswith("gitdir:"):
        raise ValueError("invalid .git pointer")
    return (root / value[7:].strip()).resolve()


def git_metadata(root):
    result = {"provider": "stdlib-index", "tracked": {}, "head_oid": None,
              "index_sha256": None, "error": None}
    try:
        directory = git_directory(root)
        raw = (directory / "index").read_bytes()
        if raw[:4] != b"DIRC" or len(raw) < 32:
            raise ValueError("invalid Git index")
        version, count = struct.unpack_from(">II", raw, 4)
        result["index_version"] = version
        if version not in (2, 3):
            raise ValueError("metadata mode supports unsplit Git index v2/v3; use --git for this index")
        if hashlib.sha1(raw[:-20]).digest() != raw[-20:]:
            raise ValueError("Git index SHA-1 checksum mismatch or unsupported object format")
        result["index_sha256"] = digest(raw)
        cursor = 12
        entries = {}
        for _ in range(count):
            start = cursor
            mode = struct.unpack_from(">I", raw, start + 24)[0]
            oid = raw[start + 40:start + 60].hex()
            flags = struct.unpack_from(">H", raw, start + 60)[0]
            cursor = start + 62
            if version == 3 and flags & 0x4000:
                cursor += 2
            end = raw.index(b"\0", cursor)
            name = raw[cursor:end].decode("utf-8", errors="surrogateescape")
            cursor = start + ((end + 1 - start + 7) // 8) * 8
            entries[name] = {"mode": format(mode, "o"), "oid": oid,
                             "stage": (flags >> 12) & 3}
        extension = cursor
        while extension + 8 <= len(raw) - 20:
            signature = raw[extension:extension + 4]
            size = struct.unpack_from(">I", raw, extension + 4)[0]
            if signature in (b"link", b"sdir"):
                raise ValueError("split or sparse index requires --git")
            extension += 8 + size
        result["tracked"] = entries
        common = directory
        if (directory / "commondir").exists():
            common = (directory / (directory / "commondir").read_text().strip()).resolve()
        head = (directory / "HEAD").read_text().strip()
        if head.startswith("ref: "):
            ref = head[5:]
            for base in (directory, common):
                if (base / ref).is_file():
                    result["head_oid"] = (base / ref).read_text().strip()
                    break
            if result["head_oid"] is None and (common / "packed-refs").is_file():
                for line in (common / "packed-refs").read_text().splitlines():
                    if line.endswith(" " + ref):
                        result["head_oid"] = line.split()[0]
                        break
        else:
            result["head_oid"] = head
    except (OSError, ValueError, struct.error, IndexError):
        result["error"] = "Git metadata unavailable or unsupported; untracked status is unknown"
        result["tracked"] = {}
    return result


def git_read(root, arguments, stdin=None):
    environment = dict(os.environ, GIT_OPTIONAL_LOCKS="0")
    value = subprocess.run(["git", "-C", str(root)] + arguments,
                           input=stdin, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                           env=environment, check=False)
    if value.returncode not in (0, 1):
        raise ValueError("read-only Git command failed: " + " ".join(arguments))
    return value


def authoritative_git(root, metadata):
    result = git_read(root, ["ls-files", "--stage", "-z"])
    if result.returncode:
        raise ValueError("git ls-files failed")
    entries = {}
    for record in result.stdout.split(b"\0"):
        if not record:
            continue
        header, name = record.split(b"\t", 1)
        mode, oid, stage = header.decode("ascii").split()
        entries[os.fsdecode(name)] = {"mode": mode, "oid": oid, "stage": int(stage)}
    metadata["tracked"] = entries
    metadata["provider"] = "read-only-git"
    metadata["error"] = None
    head = git_read(root, ["rev-parse", "--verify", "HEAD"])
    if head.returncode == 0:
        metadata["head_oid"] = head.stdout.decode("ascii").strip()
    return metadata


def ignore_rules(root, files):
    paths = [p for p in files if PurePosixPath(p).name == ".gitignore"]
    paths.sort(key=lambda p: (p.count("/"), p))
    sources = []
    try:
        directory = git_directory(root)
        info = directory / "info/exclude"
        if info.is_file():
            sources.append((".git/info/exclude", "", info))
    except (OSError, ValueError):
        pass
    for p in paths:
        sources.append((p, p.rsplit("/", 1)[0] if "/" in p else "", root / p))
    rules, unsupported = [], []
    for source, base, filename in sources:
        for number, line in enumerate(filename.read_text(encoding="utf-8-sig").splitlines(), 1):
            if not line or line.startswith("#"):
                continue
            item = {"source": source, "base": base, "line": number, "pattern": line}
            # Simplified matching is deliberately conservative about negation,
            # escapes, brackets, double-stars, and trailing whitespace.
            if line.startswith(("!", '"')) or any(c in line for c in "\\[]") or "**" in line or line.rstrip() != line:
                unsupported.append(item)
            else:
                rules.append(item)
    return rules, unsupported


def segment_glob(pattern, value):
    left, right = pattern.split("/"), value.split("/")
    return len(left) == len(right) and all(fnmatch.fnmatchcase(v, p) for p, v in zip(left, right))


def assess_ignore(name, rules, unsupported):
    hit = None
    for rule in rules:
        base = rule["base"]
        if base and not name.startswith(base + "/"):
            continue
        value = name[len(base) + 1:] if base else name
        pattern = rule["pattern"]
        directory_only = pattern.endswith("/")
        pattern = pattern.rstrip("/")
        anchored = pattern.startswith("/")
        pattern = pattern.lstrip("/")
        parts = value.split("/")
        targets = ["/".join(parts[:i]) for i in range(1, len(parts) + (0 if directory_only else 1))]
        for target in targets:
            if "/" in pattern or anchored:
                matched = segment_glob(pattern, target)
            else:
                matched = fnmatch.fnmatchcase(target.rsplit("/", 1)[-1], pattern)
            if matched:
                hit = rule
    relevant = [r for r in unsupported if not r["base"] or name.startswith(r["base"] + "/")]
    if hit:
        status = "ignored-by-repository-rule"
        if any(r["pattern"].startswith("!") for r in relevant):
            status = "unknown"
        return {"status": status, "match": hit,
                "method": "conservative-repository-ignore-files"}
    return {"status": "unknown" if relevant else "not-matched-by-repository-rules",
            "match": None, "method": "conservative-repository-ignore-files"}


def location_for(name, boundaries):
    matches = [b for b in boundaries if name.startswith(b["path"] + "/")]
    if not matches:
        return "active-checkout", "", name
    boundary = max(matches, key=lambda b: len(b["path"]))
    return boundary["location"], boundary["path"], name[len(boundary["path"]) + 1:]


def role_for(name):
    base = PurePosixPath(name).name.lower()
    if base in ("agents.md", "claude.md", "gemini.md") or base in DOT_RULES or EDITOR_DIR.search(name) or "/.clinerules/" in "/" + name or name == ".github/copilot-instructions.md" or name.startswith(".github/instructions/"):
        return "agent-entrypoint", "convention-or-editor-rule; actual exposure not inferred"
    if base == "skill.md":
        return "repository-skill", "explicit skill invocation; actual exposure not inferred"
    if name in ("rule.md", "vault/rules/rule.md"):
        return "supplemental-agent-instruction", "explicit reference; not included by root AGENTS.md"
    if name == "vault/todo/MASTER_LOOP_PROMPT_AIR.md":
        return "reusable-agent-prompt", "manual copy or explicit invocation; not an entrypoint"
    if name == "FABRIC-MASTER-DIRECTIVE.md":
        return "engineering-directive", "linked architecture guidance; not included by root AGENTS.md"
    if name.startswith("audit/"):
        return "audit-artifact", "generated or maintained audit context; not an instruction entrypoint"
    if name.startswith(("vault/verification/", "vault/audit/", "vault/punishment/")) or re.search(r"(?:AUDIT|REPORT|RESULTS|^STATUS\.|^STATE\.)", name):
        return "historical-or-generated-evidence", "path heuristic; historical claims are not rerun results"
    if name.startswith((".omc/", ".claude-flow/", ".claude/")):
        return "agent-state", "stored agent state; actual exposure not inferred"
    return "human-facing-documentation", "may contain guidance; no automatic activation assumed"


def blocks(text):
    lines = text.lstrip("\ufeff").splitlines()
    output, index = [], 0
    while index < len(lines):
        if not lines[index].strip():
            index += 1
            continue
        start = index
        fence = re.match(r"^\s*(\x60{3,}|~{3,})", lines[index])
        if fence:
            kind = "fenced-block"
            char, minimum = fence[1][0], len(fence[1])
            index += 1
            while index < len(lines):
                close = re.match(r"^\s*(\x60{3,}|~{3,})\s*$", lines[index])
                index += 1
                if close and close[1][0] == char and len(close[1]) >= minimum:
                    break
        elif re.match(r"^\s*\|", lines[index]):
            kind = "table-separator" if re.match(r"^\s*\|?\s*:?-{3,}", lines[index]) else "table-row"
            index += 1
        elif STRUCTURAL.match(lines[index]):
            kind = "heading" if re.match(r"^\s*#", lines[index]) else "separator"
            index += 1
        else:
            kind = "list-item" if LIST.match(lines[index]) else "paragraph"
            index += 1
            while index < len(lines) and lines[index].strip() and not re.match(r"^\s*(\x60{3,}|~{3,}|\|)", lines[index]) and not STRUCTURAL.match(lines[index]) and not LIST.match(lines[index]):
                index += 1
        output.append({"line_start": start + 1, "line_end": index,
                       "kind": kind, "text": "\n".join(lines[start:index])})
    return output


def heuristic(block):
    text, kind = block["text"], block["kind"]
    if kind in ("separator", "table-separator"):
        return None, "structural-separator", []
    if kind == "heading" and not re.search(r"\b(?:pass(?:ed)?|fail(?:ed)?|complete(?:d)?|production.ready|forbidden|mandatory|no mocks|must|never)\b|\d+%", text, re.I):
        return None, "structural-heading", []
    if re.search(r"world.s (?:first|best)|ceiling.level|theoretical minimum|\boptimal\b|production.grade|all edge cases|organism|polish|philosophy|vision|no mocks|mock.*forbidden", text, re.I):
        return "irreducible-judgment", "underspecified-or-mixed-judgment", ["acceptance-review"]
    if re.search(r"\bgo (?:build|test|vet|1\.)|\bmake (?:build|test|vet)|coverage|\bPASS\b|\bFAIL\b|\d+(?:\.\d+)?\s*(?:%|ms|ns/op|MB/s|Gbps)|SHA.?256|go\.work|go\.mod|go-version|\x60[^\x60]+\.(?:go|py|sh|yml|json)\x60|(?:GET|POST|PUT|DELETE) /|(?:NEXUS|SENTRY|FABRIC)_", text):
        return "mechanically-enforceable", "finite-check-candidate-unreviewed", ["source-or-evidence-check"]
    return "irreducible-judgment", "semantic-review-required", ["acceptance-review"]


def summarize_files(rows):
    return {"files": len(rows), "bytes": sum(r["bytes"] for r in rows),
            "by_location": dict(sorted(Counter(r["location"] for r in rows).items())),
            "by_role": dict(sorted(Counter(r["role"] for r in rows).items())),
            "by_root_git_state": dict(sorted(Counter(r["root_git_state"] for r in rows).items())),
            "active_checkout_files": sum(r["location"] == "active-checkout" for r in rows),
            "active_entrypoint_bytes": sum(r["bytes"] for r in rows if r["location"] == "active-checkout" and r["role"] == "agent-entrypoint"),
            "repository_skill_paths": [r["path"] for r in rows if r["location"] == "active-checkout" and r["role"] == "repository-skill"]}


def build_inventory(root, use_git=False):
    files, markers, omitted, errors = discover(root)
    metadata = git_metadata(root)
    if use_git:
        metadata = authoritative_git(root, metadata)
    tracked = metadata["tracked"]
    rules, unsupported = ignore_rules(root, files)
    gitlinks = {p: e for p, e in tracked.items() if e["mode"] == "160000"}
    boundaries = []
    for marker in markers:
        if marker["path"] == ".git":
            continue
        name = marker["path"].rsplit("/", 1)[0]
        location = "submodule" if name in gitlinks else "nested-worktree" if name.startswith(".claude/worktrees/") else "nested-repository"
        inner = git_metadata(root / name)
        boundaries.append({"path": name, "location": location, "marker": marker["path"],
                           "owner_index_available": inner["error"] is None,
                           "owner_index_entries": len(inner["tracked"]) if inner["error"] is None else None,
                           "owner_head_oid": inner["head_oid"],
                           "root_gitlink_oid": gitlinks.get(name, {}).get("oid")})
    for name, entry in gitlinks.items():
        if not any(b["path"] == name for b in boundaries):
            boundaries.append({"path": name, "location": "submodule", "marker": None,
                               "owner_index_available": False, "owner_index_entries": None,
                               "owner_head_oid": None, "root_gitlink_oid": entry["oid"]})
    boundaries.sort(key=lambda b: b["path"])
    rows, contents = [], {}
    for name in files:
        if not candidate(name):
            continue
        try:
            raw = (root / name).read_bytes()
            text = raw.decode("utf-8-sig")
        except (OSError, UnicodeError) as error:
            errors.append({"path": name, "error": type(error).__name__})
            continue
        location, owner, owner_name = location_for(name, boundaries)
        role, activation = role_for(owner_name)
        ignore = assess_ignore(name, rules, unsupported)
        if use_git and location != "submodule" and name not in tracked:
            value = git_read(root, ["check-ignore", "--no-index", "--stdin", "-z"], os.fsencode(name) + b"\0")
            ignore = {"status": "ignored" if value.returncode == 0 else "not-ignored",
                      "match": None, "method": "read-only-git-check-ignore"}
        entry = tracked.get(name)
        if location == "submodule":
            state = "submodule-content"
        elif location != "active-checkout":
            state = "nested-checkout-ignored" if ignore["status"] in ("ignored", "ignored-by-repository-rule") else "nested-checkout"
        elif entry:
            state = "tracked"
        elif metadata["error"]:
            state = "unknown"
        elif ignore["status"] in ("ignored", "ignored-by-repository-rule"):
            state = "ignored"
        else:
            state = "untracked-ignore-status-unknown" if ignore["status"] == "unknown" else "untracked"
        rows.append({"path": name, "bytes": len(raw), "sha256": digest(raw),
                     "line_count": len(text.splitlines()), "location": location,
                     "owner_root": owner or ".", "owner_path": owner_name,
                     "role": role, "role_basis": "path-and-entrypoint-conventions",
                     "activation": activation, "actual_exposure": "not-measured",
                     "instruction_candidate": role in ("agent-entrypoint", "repository-skill", "supplemental-agent-instruction", "reusable-agent-prompt", "engineering-directive"),
                     "root_git_state": state, "tracked_in_root_index": bool(entry),
                     "index_entry": entry, "ignore": ignore})
        contents[name] = text
    duplicates = {}
    for row in rows:
        duplicates.setdefault(row["sha256"], []).append(row["path"])
    inventory = {"schema_version": SCHEMA,
                 "snapshot": "working-tree-bytes; not a pristine HEAD or a historical evaluation baseline",
                 "path_base": "repository-root", "hash_algorithm": "sha256",
                 "match_policy": "document suffix .md/.mdc/.rst (case insensitive), named editor dot rules, explicit editor rule directories; never generic source directories named rules",
                 "git": {key: value for key, value in metadata.items() if key != "tracked"},
                 "ignore_limitations": ["Metadata mode does not consult global excludes or implement all Git wildmatch syntax; unsupported rules are reported, not silently certified.", "Tracked paths take precedence over ignore patterns.", "Nested worktree and submodule documents are inventoried separately from active-checkout agent instructions."],
                 "unsupported_ignore_rules": unsupported,
                 "nested_boundaries": boundaries,
                 "gitmodules_present": (root / ".gitmodules").is_file(),
                 "omitted_directories_or_links": omitted,
                 "deleted_tracked_text_paths": sorted(p for p in tracked if candidate(p) and p not in files),
                 "excluded_rule_source_paths": sorted(p for p in files if not candidate(p) and ("/rules/" in "/" + p or PurePosixPath(p).name == "rules.go")),
                 "duplicate_content": [{"sha256": h, "paths": names} for h, names in sorted(duplicates.items()) if len(names) > 1],
                 "files": rows, "summary": summarize_files(rows), "scan_errors": errors}
    return inventory, contents


def build_claims(root, inventory, contents, existing):
    old = {}
    for document in existing.get("documents", []):
        for block in document.get("blocks", []):
            if block.get("review_status") in ("source-inspected", "human-reviewed", "structural-reviewed"):
                old[(document["path"], document["sha256"], block["id"])] = block
    texts, documents = {}, []
    for row in inventory["files"]:
        records = []
        for block in blocks(contents[row["path"]]):
            text_id = digest(block["text"].encode("utf-8"))
            block_id = digest((row["path"] + "\0" + str(block["line_start"]) + "\0" + str(block["line_end"]) + "\0" + text_id).encode("utf-8"))[:24]
            texts[text_id] = block["text"]
            category, rule, checks = heuristic(block)
            record = {"id": block_id, "line_start": block["line_start"],
                      "line_end": block["line_end"], "kind": block["kind"], "text_id": text_id,
                      "category": category, "is_claim": category is not None,
                      "classification_rule": rule, "check_ids": checks,
                      "review_status": "heuristic-unreviewed" if category else "structural-heuristic",
                      "assertion_status": "not-verified" if category else "nonclaim-structural-metadata",
                      "uncertainty_id": "heuristic-not-verification" if category else "heading-may-contain-implicit-claims"}
            previous = old.get((row["path"], row["sha256"], block_id))
            if previous:
                record = previous
            records.append(record)
        documents.append({"path": row["path"], "sha256": row["sha256"],
                          "location": row["location"], "role": row["role"], "blocks": records,
                          "nonempty_lines": sum(bool(line.strip()) for line in contents[row["path"]].splitlines()),
                          "line_coverage": "complete" if all(any(b["line_start"] <= number <= b["line_end"] for b in records) for number, line in enumerate(contents[row["path"]].splitlines(), 1) if line.strip()) else "incomplete"})
    evidence = existing.get("evidence", [])
    for item in evidence:
        try:
            current = digest((root / item["path"]).read_bytes())
        except OSError:
            current = None
        item["current_sha256"] = current
        item["freshness"] = "matches-inspected-bytes" if current == item.get("sha256") else "stale-or-missing"
    by_evidence = {item["id"]: item for item in evidence}
    for document in documents:
        for block in document["blocks"]:
            if any(by_evidence.get(key, {}).get("freshness") != "matches-inspected-bytes" for key in block.get("evidence_ids", [])):
                block["review_status"] = "stale-source-review"
                block["assertion_status"] = "requires-reinspection"
    findings = existing.get("high_impact_findings", [])
    rows_by_path = {row["path"]: row for row in inventory["files"]}
    for item in findings:
        source_fresh = all(by_evidence.get(key, {}).get("freshness") == "matches-inspected-bytes" for key in item.get("evidence_ids", []))
        document_fresh = all(rows_by_path.get(ref["path"], {}).get("sha256") == ref.get("sha256") for ref in item.get("document_refs", []))
        item["review_freshness"] = "matches-inspected-bytes" if source_fresh and document_fresh else "requires-reinspection"
    claims = {"schema_version": SCHEMA,
              "scope": "All blocks in every inventoried document, including nested snapshots; code review applies only to explicitly reviewed occurrences in the active checkout.",
              "classification_is_not_truth_verification": True,
              "category_definitions": {"restates-code": "A statement describes behavior or configuration encoded in an inspected executable source. Assertion status records agreement, contradiction or partial support separately.",
                                       "mechanically-enforceable": "A finite, explicit check can enforce or test this statement after scope is specified. This label does not mean the check exists or has passed.",
                                       "irreducible-judgment": "Meaning, tradeoffs, acceptance scope or a defensible reference model still requires human/domain judgment; mixed blocks use this category with subclaims when reviewed."},
              "uncertainties": {"heuristic-not-verification": "Category is a routing suggestion from block text only. The block has not been semantically reviewed or verified; it is not safe pruning evidence.",
                                "heading-may-contain-implicit-claims": "Structural heading/separator classification only; asserted numeric/completion/mandatory headings are retained as claims. Markdown/RST structure is not a full semantic parser."},
              "heuristic_rules": {"manual-block-review": "Explicit semantic or source review of this occurrence; see reason, evidence, subclaims and uncertainty.",
                                  "structural-heading": "Heading without detected explicit assertion; nonclaim metadata.",
                                  "structural-separator": "Markup separator, not an assertion.",
                                  "underspecified-or-mixed-judgment": "Open-ended superiority, completeness, product or mock-policy wording; scope unresolved.",
                                  "finite-check-candidate-unreviewed": "Contains candidate command, measurable number, API/env or source path; needs a scoped predicate and source inspection.",
                                  "semantic-review-required": "No reviewed executable mapping; route to acceptance review."},
              "checks": existing.get("checks", [
                  {"id": "acceptance-review", "state": "proposed-human-review", "proposal": "Define owner, workload, threat model, acceptable failure behavior, and a finite acceptance contract before replacing prose with a check. No generic script establishes product quality or world-best claims."},
                  {"id": "source-or-evidence-check", "state": "proposed-not-run", "proposal": "Resolve the cited symbol/path/command against this exact source hash; compare with authenticated fresh logs or a focused regression test. Never execute commands copied from a document automatically."}]),
              "evidence": evidence, "high_impact_findings": findings,
              "documents": documents, "texts": dict(sorted(texts.items()))}
    for item in claims["checks"]:
        if item.get("source_ids"):
            item["evidence_freshness"] = "matches-inspected-bytes" if all(by_evidence.get(key, {}).get("freshness") == "matches-inspected-bytes" for key in item["source_ids"]) else "requires-reinspection"
    update_claim_summary(claims)
    return claims


def update_claim_summary(claims):
    all_blocks = [block for d in claims["documents"] for block in d["blocks"]]
    claims["summary"] = {"documents": len(claims["documents"]), "blocks": len(all_blocks),
                         "unique_block_texts": len(claims["texts"]),
                         "categories": dict(sorted(Counter(b["category"] or "nonclaim-metadata" for b in all_blocks).items())),
                         "review_status": dict(sorted(Counter(b["review_status"] for b in all_blocks).items())),
                         "unreviewed_claim_blocks": sum(b["is_claim"] and b["review_status"] == "heuristic-unreviewed" for b in all_blocks),
                         "all_nonempty_lines_segmented": all(d["line_coverage"] == "complete" for d in claims["documents"]),
                         "runtime_checks_executed_by_this_inventory": 0}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parents[2])
    parser.add_argument("--output", type=Path, default=Path("audit/context/inventory.json"))
    parser.add_argument("--claims-output", type=Path, default=Path("audit/context/claims.json"))
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--git", action="store_true", help="opt in to read-only Git subprocesses")
    mode.add_argument("--metadata-only", action="store_true", help="default: no subprocesses")
    parser.add_argument("--check", action="store_true", help="report stale outputs without writing")
    args = parser.parse_args(argv)
    root = args.root.resolve()
    output = args.output if args.output.is_absolute() else root / args.output
    claims_output = args.claims_output if args.claims_output.is_absolute() else root / args.claims_output
    try:
        existing = json.loads(claims_output.read_text(encoding="utf-8")) if claims_output.exists() else {}
        inventory, contents = build_inventory(root, args.git)
        claims = build_claims(root, inventory, contents, existing)
        stale = []
        for filename, value in ((output, inventory), (claims_output, claims)):
            expected = encode_json(value)
            if args.check:
                if not filename.is_file() or filename.read_text(encoding="utf-8") != expected:
                    stale.append(filename.name)
            else:
                filename.parent.mkdir(parents=True, exist_ok=True)
                with filename.open("w", encoding="utf-8", newline="\n") as handle:
                    handle.write(expected)
        print(encode_json({"inventory": inventory["summary"], "claims": claims["summary"],
                           "stale_outputs": stale, "scan_errors": inventory["scan_errors"]}), end="")
        return 2 if inventory["scan_errors"] else int(bool(stale))
    except (OSError, ValueError, KeyError, UnicodeError) as error:
        print(type(error).__name__ + ": " + str(error), file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
