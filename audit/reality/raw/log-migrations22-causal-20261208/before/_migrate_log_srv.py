#!/usr/bin/env python3
"""Migrate log.Printf/Println/Fatal/Fatalf to slog in nexus/cmd/server/main.go"""
import re
import sys

path = r'C:\Users\Unkno\Videos\New folder\vps manager\nexus\cmd\server\main.go'

with open(path, 'r', encoding='utf-8') as f:
    content = f.read()

# Generate replacements by processing each log.* call line
# We need to handle multiline log.Printf calls

lines = content.split('\n')

new_lines = []
i = 0
changes = 0
while i < len(lines):
    line = lines[i]
    
    # Skip non-log lines
    if 'log.' not in line:
        new_lines.append(line)
        i += 1
        continue
    
    # Check for log.Fatal("...") - single line
    m = re.match(r'^(\s*)log\.Fatal\("([^"]*)"\)', line)
    if m:
        ind = m.group(1)
        msg = m.group(2)
        new_lines.append(f'{ind}slog.Error("{msg}")')
        new_lines.append(f'{ind}os.Exit(1)')
        changes += 1
        i += 1
        continue
    
    # Check for log.Fatalf("...", args) - single line
    m = re.match(r'^(\s*)log\.Fatalf\(', line)
    if m:
        ind = m.group(1)
        rest = line[m.end():]
        # Find the matching format string and args
        new_lines.append(f'{ind}slog.Error(fmt.Sprintf({rest}')
        changes += 1
        i += 1
        continue
    
    # Check for log.Println("...") - single line
    m = re.match(r'^(\s*)log\.Println\(', line)
    if m:
        ind = m.group(1)
        rest = line[m.end():]
        new_lines.append(f'{ind}slog.Info({rest}')
        changes += 1
        i += 1
        continue
    
    # Handle multiline log.Printf
    stripped = line.strip()
    if stripped.startswith('log.Printf('):
        # Collect the full log.Printf call (may span multiple lines)
        call_lines = [line]
        j = i + 1
        paren_depth = line.count('(') - line.count(')')
        while j < len(lines) and paren_depth > 0:
            call_lines.append(lines[j])
            paren_depth += lines[j].count('(') - lines[j].count(')')
            j += 1
        
        full_call = '\n'.join(call_lines)
        indent = re.match(r'^(\s*)', line).group(1)
        
        # Convert to slog.Info with the same format args
        converted = full_call.replace('log.Printf(', 'slog.Info(fmt.Sprintf(', 1)
        # Add closing paren for the fmt.Sprintf wrapping
        # Find the last ) to add another )
        last_close = converted.rfind(')')
        if last_close >= 0:
            converted = converted[:last_close] + ')' + converted[last_close:]
        
        new_lines.append(converted)
        changes += 1
        i = j
        continue
    
    # Check for log.Printf("...", args) - single line
    m = re.match(r'^(\s*)log\.Printf\(', line)
    if m:
        ind = m.group(1)
        rest = line[m.end():]
        new_lines.append(f'{ind}slog.Info(fmt.Sprintf({rest}')
        changes += 1
        i += 1
        continue
    
    # If we get here it's a log. line we didn't handle
    new_lines.append(line)
    i += 1

result = '\n'.join(new_lines)
print(f"Changes: {changes}")

with open(path, 'w', encoding='utf-8') as f:
    f.write(result)

print("Done")
