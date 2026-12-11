$ErrorActionPreference = 'Stop'
$RegPath = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings'
$Snapshot = Join-Path $PSScriptRoot 'proxy-before.json'
Get-ItemProperty -Path $RegPath -Name ProxyEnable,ProxyServer,ProxyOverride -ErrorAction SilentlyContinue |
  Select-Object ProxyEnable,ProxyServer,ProxyOverride |
  ConvertTo-Json | Set-Content -Encoding UTF8 $Snapshot
Set-ItemProperty -Path $RegPath -Name ProxyEnable -Type DWord -Value 1
Set-ItemProperty -Path $RegPath -Name ProxyServer -Type String -Value 'http=127.0.0.1:1080;https=127.0.0.1:1080'
Set-ItemProperty -Path $RegPath -Name ProxyOverride -Type String -Value 'localhost;127.0.0.1;<local>;localhost;*.sryze.cc;*.trycloudflare.com;*.cloudflare.com;*.cloudflared.com'
Write-Host 'Fabric user proxy enabled: 127.0.0.1:1080'
Write-Host 'Rollback: powershell -ExecutionPolicy Bypass -File disable-proxy.ps1'
