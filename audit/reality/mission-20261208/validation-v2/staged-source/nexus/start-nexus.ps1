$env:NEXUS_PORT = '9092'
$env:NEXUS_ID = 'nexus-test'
$env:RAFT_ENABLED = 'true'
$env:RAFT_SINGLE_NODE = 'true'
$env:NEXUS_AUTH_TOKEN = 'test-token-123'

$p = Start-Process -NoNewWindow -FilePath '.\nexus-server.exe' -RedirectStandardOutput 'nexus-stdout.log' -RedirectStandardError 'nexus-stderr.log' -PassThru
Write-Output "PID: $($p.Id)"
Start-Sleep -Seconds 5
Write-Output "--- stdout ---"
Get-Content 'nexus-stdout.log' -Tail 50
Write-Output ""
Write-Output "--- stderr ---"
Get-Content 'nexus-stderr.log' -Tail 50
