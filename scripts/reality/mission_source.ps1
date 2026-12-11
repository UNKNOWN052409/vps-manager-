param([string]$Repository = (Get-Location).Path, [string]$OutputName = 'source')
$ErrorActionPreference = 'Stop'
# Use the native Windows tar program for local file transport only. No compression.
$root = [IO.Path]::GetFullPath($Repository)
if ($OutputName -notmatch '^source(-[a-z0-9]+)?$') { throw 'Invalid source output name' }
$out = Join-Path $root ('audit\reality\mission-20261208\' + $OutputName)
if (Test-Path -LiteralPath $out) { throw 'Source destination exists; refuse overwrite' }
New-Item -ItemType Directory -Path $out | Out-Null
Push-Location $root
try {
    $all = @(git -c core.quotepath=false ls-files --cached --others --exclude-standard)
    if ($LASTEXITCODE -ne 0) { throw 'Cannot list source inputs' }
    $prefixes = @('chaos/harness/','client/','nexus/','protocol/','scale_test/','sentry/','scripts/','npm-package/','bridge-pkg/','transfer/','packages/fabric-cell/','audit/reality/experiments.json')
    $selected = New-Object 'System.Collections.Generic.List[string]'
    $excluded = New-Object 'System.Collections.Generic.List[string]'
    foreach ($relative in ($all | Sort-Object -Unique)) {
        $inside = $relative -in @('go.work','go.work.sum','Makefile','AGENTS.md','CLAUDE.md','browser-test-real.js')
        foreach ($prefix in $prefixes) { if ($relative.StartsWith($prefix)) { $inside = $true } }
        if (-not $inside) { continue }
        $full = Join-Path $root $relative
        if (-not (Test-Path -LiteralPath $full -PathType Leaf)) { continue }
        $item = Get-Item -LiteralPath $full
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Refuse symlink: $relative" }
        $extension = [IO.Path]::GetExtension($relative).ToLowerInvariant()
        $sourceExtension = $extension -in @('.go','.mod','.sum','.work','.py','.js','.cjs','.mjs','.ts','.tsx','.jsx','.json','.yaml','.yml','.sh','.ps1','.html','.css','.toml','.md','.txt','.proto','.cmd','.bat','.conf','.sql','.svg')
        $sourceName = [IO.Path]::GetFileName($relative) -in @('Dockerfile','Makefile','go.work','go.work.sum')
        if ((-not $sourceExtension -and -not $sourceName) -or $relative -match '(^|/)(node_modules|\.git|\.gocache|__pycache__|dist|build|bin/linux|bin/windows|bin/darwin)/|(^|/)\.env($|\.)|\.(pem|key|p12|pfx|db|sqlite|sqlite3|exe|dll|zip|tgz|gz|xz|pprof|so|a|wasm)$' -or $item.Length -gt 16MB) {
            $excluded.Add($relative)
            continue
        }
        $selected.Add($relative)
    }
    [IO.File]::WriteAllLines((Join-Path $out 'files.txt'), $selected, (New-Object System.Text.UTF8Encoding($false)))
    [IO.File]::WriteAllLines((Join-Path $out 'excluded.txt'), $excluded, (New-Object System.Text.UTF8Encoding($false)))
    & "$env:WINDIR\System32\tar.exe" -cf (Join-Path $out 'source.tar') -T (Join-Path $out 'files.txt')
    if ($LASTEXITCODE -ne 0) { throw 'Native source archive failed' }
    [ordered]@{schema=1; source_files=$selected.Count; excluded_files=$excluded.Count; archive_bytes=(Get-Item -LiteralPath (Join-Path $out 'source.tar')).Length; recorded_utc=[DateTime]::UtcNow.ToString('o'); source_hashes='Measured after transport on cluster'; scope='Existing selected module and validation source, no credentials, database state, ignored files or native binary archives'} | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $out 'transport.json') -Encoding UTF8
    Get-Content -LiteralPath (Join-Path $out 'transport.json')
} finally { Pop-Location }
