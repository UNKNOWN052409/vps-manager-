param([string]$Repository = (Get-Location).Path)
$ErrorActionPreference = 'Stop'
# Windows file preservation only. Do not build, run tests, or hash the repository.
$root = [IO.Path]::GetFullPath($Repository)
$out = Join-Path $root 'audit\reality\mission-20261208\baseline'
if (Test-Path -LiteralPath $out) { throw 'Baseline destination already exists; do not overwrite' }
New-Item -ItemType Directory -Path $out | Out-Null
Push-Location $root
try {
    git diff --binary --output="$out\tracked.patch" HEAD
    if ($LASTEXITCODE -ne 0) { throw 'Cannot preserve tracked diff' }
    git status --porcelain=v1 | Set-Content -LiteralPath (Join-Path $out 'status.txt') -Encoding UTF8
    git for-each-ref --format='%(refname) %(objectname)' | Set-Content -LiteralPath (Join-Path $out 'refs.txt') -Encoding UTF8
    git log -8 --format='%H %s' | Set-Content -LiteralPath (Join-Path $out 'history.txt') -Encoding UTF8
    $rows = @()
    # -c core.quotepath=false retains non-ASCII path bytes through PowerShell.
    $paths = @(git -c core.quotepath=false ls-files --others --exclude-standard)
    if ($LASTEXITCODE -ne 0) { throw 'Cannot inventory untracked files' }
    $prefixes = @('nexus/', 'sentry/', 'protocol/', 'scripts/', 'npm-package/', 'client/', 'workers/', 'packages/', 'bridge-pkg/', 'transfer/')
    foreach ($relative in $paths) {
        if ($relative.StartsWith('audit/')) { continue }
        $selected = $relative -in @('AGENTS.md','CLAUDE.md','go.work','go.work.sum')
        foreach ($prefix in $prefixes) { if ($relative.StartsWith($prefix)) { $selected = $true } }
        if (-not $selected) { continue }
        $full = Join-Path $root $relative
        if (-not (Test-Path -LiteralPath $full -PathType Leaf)) { continue }
        $item = Get-Item -LiteralPath $full
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Refuse reparse point: $relative" }
        if ($item.Length -gt 16MB) { throw "Untracked source exceeds preservation bound: $relative" }
        if ($relative -match '(^|/)\.env($|\.)|\.(pem|key|p12|pfx|db|sqlite|sqlite3)$') { throw "Sensitive file needs scope: $relative" }
        $target = Join-Path (Join-Path $out 'untracked') $relative
        New-Item -ItemType Directory -Path (Split-Path -Parent $target) -Force | Out-Null
        [IO.File]::Copy($full, $target, $false)
        $rows += [pscustomobject]@{path=$relative; bytes=$item.Length; last_write_utc=$item.LastWriteTimeUtc.ToString('o')}
    }
    $manifest = [ordered]@{schema=1; observed_utc=[DateTime]::UtcNow.ToString('o'); head=(git rev-parse HEAD); branch=(git branch --show-current); tracked_diff='tracked.patch'; untracked_source_files=$rows; scope='All tracked modifications as binary patch; selected untracked source bytes. Existing ignored credentials, registrations, data and prior audit evidence stay in place. Not a full disaster recovery backup.'; copied_files=$rows.Count; copied_bytes=($rows | Measure-Object -Property bytes -Sum).Sum; hashing='Not performed locally; source hashes are measured on the cluster.'}
    $manifest | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath (Join-Path $out 'manifest.json') -Encoding UTF8
    [pscustomobject]$manifest | Select-Object schema,head,branch,copied_files,copied_bytes,scope | ConvertTo-Json
} finally { Pop-Location }
