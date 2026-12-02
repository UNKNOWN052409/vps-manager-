# Fabric — All Features at Once
# Run as Administrator in PowerShell

$ErrorActionPreference = "Stop"
$Host.UI.RawUI.WindowTitle = "Fabric — All Features"

$TOKEN = "a304a6a1f0e7605b733cf86236f84f1fb0cdb36fd879c949c7d56d5f32a99b50"
$NEXUS = "ourproxy.sryze.cc:443"

Write-Host "╔════════════════════════════════════════╗" -ForegroundColor Cyan
Write-Host "║  Fabric v4 — Starting All Features    ║" -ForegroundColor Cyan
Write-Host "╚════════════════════════════════════════╝" -ForegroundColor Cyan
Write-Host ""

# ── 1. Start Fabric (auto-connect to Nexus) ──
Write-Host "[1/3] Starting Fabric auto-connect..." -ForegroundColor Yellow
$job1 = Start-Job -ScriptBlock {
    param($nexus)
    $env:FABRIC_STATE_DIR = "$env:USERPROFILE\.fabric"
    fabric $nexus
} -ArgumentList $NEXUS
Write-Host "  ✓ Fabric auto-connect started in background" -ForegroundColor Green

Start-Sleep -Seconds 3

# ── 2. Start Compute Cell ──
Write-Host "[2/3] Starting Fabric Cell (compute)..." -ForegroundColor Yellow
$job2 = Start-Job -ScriptBlock {
    param($nexus, $token)
    fabric-cell connect $nexus $token "win-laptop-main"
} -ArgumentList $NEXUS, $TOKEN
Write-Host "  ✓ Cell started in background" -ForegroundColor Green

Start-Sleep -Seconds 2

# ── 3. Start Bandwidth Proxy ──
Write-Host "[3/3] Starting Bandwidth Proxy (internet sharing)..." -ForegroundColor Yellow
$job3 = Start-Job -ScriptBlock {
    param($nexus, $token)
    fabric-cell internet $nexus $token --phone
} -ArgumentList $NEXUS, $TOKEN
Write-Host "  ✓ Bandwidth proxy started in background" -ForegroundColor Green

Start-Sleep -Seconds 2

Write-Host ""
Write-Host "╔════════════════════════════════════════╗" -ForegroundColor Cyan
Write-Host "║  ALL 3 FEATURES ARE RUNNING           ║" -ForegroundColor Cyan
Write-Host "╠════════════════════════════════════════╣" -ForegroundColor Cyan
Write-Host "║  1. Auto-connect (Nexus)              ║" -ForegroundColor Green
Write-Host "║  2. Compute Cell (win-laptop-main)     ║" -ForegroundColor Green
Write-Host "║  3. Bandwidth Proxy (:1080)           ║" -ForegroundColor Green
Write-Host "╠════════════════════════════════════════╣" -ForegroundColor Cyan
Write-Host "║  Proxy: http://127.0.0.1:1080         ║" -ForegroundColor White
Write-Host "║  PAC:   http://127.0.0.1:1081/proxy.pac ║" -ForegroundColor White
Write-Host "╚════════════════════════════════════════╝" -ForegroundColor Cyan
Write-Host ""
Write-Host "Press Ctrl+C to stop everything"
Write-Host ""

# Wait for all jobs
$jobs = @($job1, $job2, $job3)
while ($true) {
    $running = ($jobs | Where-Object { $_.State -eq 'Running' }).Count
    $failed = ($jobs | Where-Object { $_.State -eq 'Failed' }).Count
    $completed = ($jobs | Where-Object { $_.State -eq 'Completed' }).Count
    
    Write-Host "`rJobs: $running running | $completed completed | $failed failed" -NoNewline
    
    if ($failed -gt 0) {
        foreach ($j in $jobs) {
            if ($j.State -eq 'Failed') {
                Write-Host ""
                Write-Host "Job failed: $($j.Error)" -ForegroundColor Red
            }
        }
    }
    
    Start-Sleep -Seconds 5
    
    # Receive any output
    foreach ($j in $jobs) {
        Receive-Job $j -ErrorAction SilentlyContinue | Out-Null
    }
}