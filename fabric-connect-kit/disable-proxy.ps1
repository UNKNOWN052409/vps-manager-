$ErrorActionPreference = 'Stop'
$RegPath = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings'
$Snapshot = Join-Path $PSScriptRoot 'proxy-before.json'
if (Test-Path $Snapshot) {
  $s = Get-Content $Snapshot | ConvertFrom-Json
  if ($null -ne $s.ProxyEnable) { Set-ItemProperty -Path $RegPath -Name ProxyEnable -Type DWord -Value ([int]$s.ProxyEnable) } else { Set-ItemProperty -Path $RegPath -Name ProxyEnable -Type DWord -Value 0 }
  if ($s.ProxyServer) { Set-ItemProperty -Path $RegPath -Name ProxyServer -Type String -Value $s.ProxyServer }
  if ($s.ProxyOverride) { Set-ItemProperty -Path $RegPath -Name ProxyOverride -Type String -Value $s.ProxyOverride }
  Write-Host 'Previous proxy settings restored.'
} else {
  Set-ItemProperty -Path $RegPath -Name ProxyEnable -Type DWord -Value 0
  Write-Host 'Proxy disabled (no snapshot found).'
}
