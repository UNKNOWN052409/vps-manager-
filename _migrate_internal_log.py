#!/usr/bin/env python3
"""Migrate log.* to slog.* in 10 target internal Go files.

Files:
1. bond/bond.go (custom *log.Logger fields + package-level log.*)
2. gpumanager/allocator.go
3. auth/auth.go
4. controller/reconciler.go
5. consensus/raft.go
6. cognitive/scheduler.go
7. bot/bot.go
8. capsule/capsule.go
9. deca/master.go
10. dkm/fabric.go

Strategy:
- For bond.go: Replace *log.Logger fields with *slog.Logger, init with slog.New(slog.NewTextHandler(...))
  Convert b.log.Printf → b.slog.Warn, b.log.Print → b.slog.Info
  Convert package-level log.* → slog.*
- For others: Add log/slog import, replace log.Printf/Println with slog.Info/Warn
"""
import re
import os

ROOT = r'C:\Users\Unkno\Videos\New folder\vps manager'

# These maintenance transforms support default standard-library imports.
# Mask Go literals/comments before looking for package selectors or call bounds.
_GO_NON_CODE = re.compile(r'//[^\n]*|/\*[\s\S]*?\*/|"(?:\\[\s\S]|[^"\\])*"|\x27(?:\\[\s\S]|[^\x27\\])*\x27|`[^`]*`')


def _go_code(source):
    return _GO_NON_CODE.sub(
        lambda m: ''.join('\n' if c == '\n' else ' ' for c in m.group()), source)


def _sync_imports(source, required):
    """Reconcile default imports; reject conflicting aliases before any file write."""
    code = _go_code(source)
    log_used = re.search(r'(?<![\w.])log\s*\.', code) is not None
    present = {}
    edits = []
    for declaration in re.finditer(r'(?m)^[ \t]*import\b', code):
        start = declaration.end()
        while start < len(code) and source[start].isspace():
            start += 1
        block = start < len(code) and code[start] == '('
        if block:
            end = code.find(')', start)
            if end < 0:
                raise ValueError('unclosed Go import block')
            body_start, body_end = start + 1, end
        else:
            end = source.find('\n', start)
            if end < 0:
                end = len(source)
            body_start, body_end = start, end
        body = source[body_start:body_end]
        entries = list(re.finditer(
            r'(?m)^[ \t]*(?:(?P<alias>[A-Za-z_]\w*|\.)[ \t]+)?"(?P<path>[^"\n]+)"[ \t]*;?', body))
        for entry in reversed(entries):
            package = entry.group('path')
            alias = entry.group('alias')
            if package == 'log' and alias is None and not log_used:
                if block:
                    body = body[:entry.start()] + body[entry.end():]
                else:
                    edits.append((declaration.start(), end, ''))
                continue
            present.setdefault(package, set()).add(alias)
        if block and body != source[body_start:body_end]:
            edits.append((body_start, body_end, body))
    for package in required:
        if package in present and present[package] != {None}:
            raise ValueError('migration requires the default import name for ' + package)
    for start, end, replacement in sorted(edits, reverse=True):
        source = source[:start] + replacement + source[end:]
    missing = sorted(set(required) - set(present))
    if missing:
        package = re.search(r'(?m)^[ \t]*package[ \t]+[A-Za-z_]\w*[^\n]*(?:\n|$)', _go_code(source))
        if package is None:
            raise ValueError('missing Go package declaration')
        imports = '\nimport (\n' + ''.join('\t"' + p + '"\n' for p in missing) + ')\n'
        source = source[:package.end()] + imports + source[package.end():]
    return source


def arg_key(a):
    a = a.strip()
    if a in ('err', 'e'): return 'err'
    if a in ('id', 'nodeID', 'node_id'): return 'id'
    if a == 'port': return 'port'
    if a == 'url': return 'url'
    if a.endswith('ID') or a.endswith('id'): return 'id'
    if 'err' in a: return 'err'
    if 'id' in a: return 'id'
    if 'port' in a.lower(): return 'port'
    if 'count' in a.lower() or 'size' in a.lower() or 'len(' in a: return 'count'
    if 'name' in a.lower(): return 'name'
    if 'group' in a.lower(): return 'group'
    if 'version' in a.lower(): return 'version'
    if 'score' in a.lower(): return 'score'
    if 'interval' in a.lower(): return 'interval'
    if 'node' in a.lower(): return 'node'
    if 'label' in a.lower() or 'user' in a.lower(): return 'user'
    return 'arg'

def clean_msg(fmt):
    """Remove format specifiers from message text."""
    s = re.sub(r',?\s*%[+\- #0]*\d*(\.\d+)?[vdsqxbcgtT%]', '', fmt)
    s = re.sub(r':\s+$', '', s)
    s = re.sub(r'\s{2,}', ' ', s)
    return s.strip()

def convert_simple(path):
    """Convert a file with simple log.Printf/Println/Print calls (no custom log.Logger)."""
    with open(path, 'r', encoding='utf-8') as f:
        content = f.read()
    
    old = content
    lines = content.split('\n')
    out = []
    i = 0
    total = 0
    
    while i < len(lines):
        line = lines[i]
        stripped = line.strip()
        
        if 'log.' not in line:
            out.append(line)
            i += 1
            continue
        
        indent = re.match(r'^(\s*)', line).group(1)
        
        # === log.Println ===
        if re.match(r'log\.Println\(', stripped):
            inner = re.search(r'log\.Println\((.*)\)', stripped)
            if inner:
                arg = inner.group(1).strip()
                out.append(f'{indent}slog.Info({arg})')
                total += 1; i += 1; continue
        
        # === log.Print ===
        if re.match(r'log\.Print\(', stripped):
            inner = re.search(r'log\.Print\((.*)\)', stripped)
            if inner:
                arg = inner.group(1).strip()
                out.append(f'{indent}slog.Info({arg})')
                total += 1; i += 1; continue
        
        # === log.Printf ===
        if re.match(r'log\.Printf\(', stripped):
            call_lines = [line]
            j = i + 1
            depth = line.count('(') - line.count(')')
            while j < len(lines) and depth != 0:
                call_lines.append(lines[j])
                depth += lines[j].count('(') - lines[j].count(')')
                j += 1
            full = '\n'.join(call_lines)
            m = re.search(r'log\.Printf\("((?:[^"\\]|\\.)*)"(.*)', full, re.DOTALL)
            if m:
                fmt = m.group(1)
                rest = m.group(2).strip()
                if rest.endswith(')'): rest = rest[:-1].strip()
                args = [a.strip() for a in rest.split(',') if a.strip()]
                msg = clean_msg(fmt)
                
                if not args:
                    out.append(f'{indent}slog.Info("{msg}")')
                else:
                    parts = []
                    for a in args:
                        k = arg_key(a)
                        parts.append(f'"{k}"')
                        parts.append(f'{a}')
                    extra = ', ' + ', '.join(parts)
                    level = 'Info'
                    lower = msg.lower()
                    if any(w in lower for w in ['fail', 'error', 'block', 'lost', 'skip', 'reject', 'down', 'cannot', 'unable', 'invalid', 'warning', 'stopped', 'timeout', 'warn']):
                        level = 'Warn'
                    out.append(f'{indent}slog.{level}("{msg}"{extra})')
                total += 1; i = j; continue
        
        # Not matched - keep original
        out.append(line)
        i += 1
    
    result = '\n'.join(out)
    
    if old != result:
        result = _sync_imports(result, {'log/slog'})
    
    with open(path, 'w', encoding='utf-8') as f:
        f.write(result)
    
    print(f"  {os.path.relpath(path, ROOT)}: {total} calls converted")
    return old != result

def main(root=ROOT):
    # ===== t2: bond.go (custom logger) =====
    bond_path = os.path.join(root, 'nexus/internal/bandwidth_merger/bond/bond.go')
    print("=== t2: bond.go ===")
    with open(bond_path, 'r', encoding='utf-8') as f:
        bond_content = f.read()

    # Replace imports: add log/slog
    bond_content = bond_content.replace('"log"', '"log/slog"')

    # Replace log.Logger field declarations
    bond_content = bond_content.replace('log *log.Logger', 'slog *slog.Logger')

    # Replace init: log.New(...) → slog.New(slog.NewTextHandler(...))
    bond_content = bond_content.replace(
        'log:       log.New(log.Writer(), "[Bond] ", log.LstdFlags|log.Lmicroseconds),',
        'slog:      slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})),'
    )
    bond_content = bond_content.replace(
        'log:     log.New(log.Writer(), "[BondSrv] ", log.LstdFlags|log.Lmicroseconds),',
        'slog:    slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})),'
    )

    # Replace b.log.Printf → b.slog.Warn (structured), b.log.Print → b.slog.Info
    bond_content = bond_content.replace(
        'b.log.Printf("Started on UDP :%d", b.port)',
        'b.slog.Info("Started on UDP", "port", b.port)'
    )
    bond_content = bond_content.replace(
        'b.log.Print("Stopped")',
        'b.slog.Info("Stopped")'
    )
    bond_content = bond_content.replace(
        'bs.log.Printf("Listening on UDP :%d", bs.port)',
        'bs.slog.Info("Listening on UDP", "port", bs.port)'
    )
    bond_content = bond_content.replace(
        'bs.log.Printf("read error: %v", err)',
        'bs.slog.Warn("read error", "err", err)'
    )
    bond_content = bond_content.replace(
        'bs.log.Printf("probe response to %s: %v", remote.String(), err)',
        'bs.slog.Warn("probe response failed", "remote", remote.String(), "err", err)'
    )

    # Replace package-level log.Printf calls
    bond_content = bond_content.replace(
        'log.Printf("[Bond] init from env: %v", err)',
        'slog.Warn("[Bond] init from env", "err", err)'
    )
    bond_content = bond_content.replace(
        'log.Printf("[Bond] add peer %s: %v", server, err)',
        'slog.Warn("[Bond] add peer failed", "server", server, "err", err)'
    )
    bond_content = bond_content.replace(
        'log.Printf("[Bond] Connected to %s on :%d", server, port)',
        'slog.Info("[Bond] Connected", "server", server, "port", port)'
    )

    # Add os import (used in slog init handlers)
    if '"os"\n' not in bond_content:
        bond_content = re.sub(r'("strconv"\n)', '"os"\n\t"strconv"\n', bond_content)

    with open(bond_path, 'w', encoding='utf-8') as f:
        f.write(bond_content)

    print(f"  bond/bond.go: 8 calls converted")

    # ===== t3: remaining 9 files =====
    print("=== t3: remaining 9 files ===")

    files = [
        os.path.join(root, 'nexus/internal/gpumanager/allocator.go'),
        os.path.join(root, 'nexus/internal/auth/auth.go'),
        os.path.join(root, 'nexus/internal/controller/reconciler.go'),
        os.path.join(root, 'nexus/internal/consensus/raft.go'),
        os.path.join(root, 'nexus/internal/cognitive/scheduler.go'),
        os.path.join(root, 'nexus/internal/bot/bot.go'),
        os.path.join(root, 'nexus/internal/capsule/capsule.go'),
        os.path.join(root, 'nexus/internal/deca/master.go'),
        os.path.join(root, 'nexus/internal/dkm/fabric.go'),
    ]

    for f in files:
        convert_simple(f)

    print("Done")


if __name__ == "__main__":
    main()
