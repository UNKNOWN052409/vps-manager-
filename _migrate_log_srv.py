#!/usr/bin/env python3
"""Migrate standalone server log calls; importing this module never edits files."""
import re

DEFAULT_PATH = r'C:\Users\Unkno\Videos\New folder\vps manager\nexus\cmd\server\main.go'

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


def convert_source(content):
    """Convert standalone calls while retaining nested arguments and fatal exit."""
    code = _go_code(content)
    edits = []
    required = set()
    calls = re.finditer(r'(?m)^(?P<indent>[ \t]*)log\.(?P<kind>Fatalf|Fatal|Printf|Println)[ \t]*\(', code)
    for call in calls:
        opening = call.end() - 1
        depth = 1
        closing = opening + 1
        while closing < len(code) and depth:
            if code[closing] == '(':
                depth += 1
            elif code[closing] == ')':
                depth -= 1
            closing += 1
        if depth:
            raise ValueError('unclosed log call')
        args = content[opening + 1:closing - 1]
        kind = call.group('kind')
        required.update({'fmt', 'log/slog'})
        if kind in ('Fatalf', 'Printf'):
            message = 'fmt.Sprintf(' + args + ')'
        elif kind == 'Fatal':
            message = 'fmt.Sprint(' + args + ')'
        else:
            message = 'strings.TrimSuffix(fmt.Sprintln(' + args + '), "\\n")'
            required.add('strings')
        indent = call.group('indent')
        level = 'Error' if kind.startswith('Fatal') else 'Info'
        replacement = indent + 'slog.' + level + '(' + message + ')'
        if kind.startswith('Fatal'):
            replacement += '\n' + indent + 'os.Exit(1)'
            required.add('os')
        edits.append((call.start(), closing, replacement))
    result = content
    for start, end, replacement in reversed(edits):
        result = result[:start] + replacement + result[end:]
    if edits:
        result = _sync_imports(result, required)
    return result, len(edits)


def convert_file(path):
    with open(path, 'r', encoding='utf-8') as source:
        content = source.read()
    result, changes = convert_source(content)
    if result != content:
        with open(path, 'w', encoding='utf-8') as target:
            target.write(result)
    return changes


def main(path=DEFAULT_PATH):
    print(f'Changes: {convert_file(path)}')
    print('Done')


if __name__ == '__main__':
    main()
