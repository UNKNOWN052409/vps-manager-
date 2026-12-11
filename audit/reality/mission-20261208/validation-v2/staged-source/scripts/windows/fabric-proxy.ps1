<#
Fabric Windows system proxy helper.

Modes:
  -Enable      Set WinINET user proxy to Fabric Core reverse proxy.
  -Disable     Disable WinINET user proxy.
  -Check       Print status and test egress IP through proxy.
  -Watchdog    Keep proxy enabled while local Fabric proxy is healthy; disable on failure.

Notes:
- This is user-level WinINET proxy (Chrome/Edge/Windows apps). WinHTTP needs admin.
- Core/tunnel domains are bypassed to prevent proxy recursion/bootstrapping loops.
#>
param(
  [switch]$Enable,
  [switch]$Disable,
  [switch]$Check,
  [switch]$Watchdog,
  [string]$Proxy = '127.0.0.1:1080',
  [string]$CoreHost = 'ourproxy.sryze.cc',
  [int]$IntervalSec = 15
)

$ErrorActionPreference = 'Stop'
$RegPath = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings'
$Bypass = @(
  'localhost',
  '127.0.0.1',
  '<local>',
  $CoreHost,
  '*.sryze.cc',
  '*.trycloudflare.com',
  '*.cloudflare.com',
  '*.cloudflared.com'
) -join ';'

function Set-FabricProxy {
  Set-ItemProperty -Path $RegPath -Name ProxyEnable -Type DWord -Value 1
  Set-ItemProperty -Path $RegPath -Name ProxyServer -Type String -Value "http=$Proxy;https=$Proxy"
  Set-ItemProperty -Path $RegPath -Name ProxyOverride -Type String -Value $Bypass
  Write-Host "Fabric proxy enabled: $Proxy"
  Write-Host "Bypass: $Bypass"
}

function Disable-FabricProxy {
  Set-ItemProperty -Path $RegPath -Name ProxyEnable -Type DWord -Value 0
  Write-Host 'Fabric proxy disabled'
}

function Test-FabricProxy {
  try {
    $uri = 'https://api.ipify.org'
    $proxyUri = "http://$Proxy"
    $ip = (Invoke-WebRequest -UseBasicParsing -Uri $uri -Proxy $proxyUri -TimeoutSec 12).Content.Trim()
    if ($ip) { Write-Host "Fabric proxy OK: $ip"; return $true }
  } catch {
    Write-Warning "Fabric proxy test failed: $($_.Exception.Message)"
  }
  return $false
}

function Show-Status {
  $v = Get-ItemProperty -Path $RegPath -Name ProxyEnable,ProxyServer,ProxyOverride -ErrorAction SilentlyContinue
  $v | Format-List ProxyEnable,ProxyServer,ProxyOverride
  [void](Test-FabricProxy)
}

if ($Enable) { Set-FabricProxy; exit 0 }
if ($Disable) { Disable-FabricProxy; exit 0 }
if ($Check) { Show-Status; exit 0 }
if ($Watchdog) {
  Write-Host "Fabric proxy watchdog started. Ctrl+C to stop."
  while ($true) {
    if (Test-FabricProxy) {
      Set-FabricProxy
    } else {
      # Fail open: if Fabric proxy path dies, do not trap the laptop in a broken proxy.
      Disable-FabricProxy
    }
    Start-Sleep -Seconds $IntervalSec
  }
}

Show-Status
