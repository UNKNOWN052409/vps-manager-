$env:SENTRY_NODE_ID = 'test-node-1'
$env:NEXUS_AUTH_TOKEN = 'test-token-123'
$env:NEXUS_ADDR = 'localhost:9092'
$env:SENTRY_GROUP = 'test-group'
$env:SENTRY_SERVICES = 'web:8080,api:3000'
$env:SENTRY_OFFERING = 'type=full,cpu=4:2.5,ram=8,disk=100,bw=1000'

Write-Output "Starting sentry agent test-node-1 connecting to localhost:9092..."
$p = Start-Process -NoNewWindow -FilePath '.\sentry-agent.exe' -RedirectStandardOutput 'sentry-stdout.log' -RedirectStandardError 'sentry-stderr.log' -PassThru
Write-Output "PID: $($p.Id)"
Start-Sleep -Seconds 3
Write-Output "--- stderr (last 20 lines) ---"
Get-Content 'sentry-stderr.log' -Tail 20
