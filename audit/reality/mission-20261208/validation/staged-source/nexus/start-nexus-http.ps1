$env:NEXUS_PORT = '9092'
$env:NEXUS_ID = 'nexus-test'
$env:RAFT_ENABLED = 'true'
$env:RAFT_SINGLE_NODE = 'true'
$env:NEXUS_AUTH_TOKEN = 'test-token-123'
$env:NEXUS_DISABLE_TLS = 'true'

Write-Output "Starting Nexus on port 9092 (HTTP, no TLS)..."
$p = Start-Process -NoNewWindow -FilePath '.\nexus-server.exe' -RedirectStandardOutput 'nexus-stdout.log' -RedirectStandardError 'nexus-stderr.log' -PassThru
Write-Output "PID: $($p.Id)"
Start-Sleep -Seconds 5
Write-Output "--- stderr (last 30 lines) ---"
Get-Content 'nexus-stderr.log' -Tail 30
