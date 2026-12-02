@echo off
setlocal enabledelayedexpansion

echo ========================================
echo   STUDIO ROUTER BANDWIDTH ROUTING
echo   Sab devices ka internet Studio se!
echo ========================================
echo.

:: Step 1: Check if proxy is running
netstat -ano | findstr ":8080" | findstr "LISTEN" >nul
if errorlevel 1 (
    echo [!] Proxy not running. Starting...
    start "" "%~dp0studio-proxy.exe"
    timeout /t 3 >nul
    echo [✓] Proxy started
) else (
    echo [✓] Proxy already running
)

:: Step 2: Enable Internet Connection Sharing
:: This makes this laptop a gateway for other devices
echo.
echo [*] Enabling IP forwarding (routing)...
:: Check if IP forwarding is already enabled
reg query "HKLM\SYSTEM\CurrentControlSet\Services\Tcpip\Parameters" /v IPEnableRouter | find "0x1" >nul
if errorlevel 1 (
    reg add "HKLM\SYSTEM\CurrentControlSet\Services\Tcpip\Parameters" /v IPEnableRouter /t REG_DWORD /d 1 /f >nul
    echo [✓] IP forwarding enabled
    echo [!] Reboot needed for full effect
) else (
    echo [✓] IP forwarding already enabled
)

:: Step 3: Enable ICS for Ethernet interface
echo.
echo [*] Internet Connection Sharing...
echo [i] You need to manually enable ICS in:
echo     Network Settings ^> Advanced ^> Internet Connection Sharing
echo     Ethernet (which has internet) ^> WiFi (to share)
echo.

:: Step 4: Show current status
echo ============== STATUS =================
echo Tunnel: styles-breach-terms-ownership.trycloudflare.com
echo Proxy:  http://127.0.0.1:8080
echo SOCKS5: 127.0.0.1:1080
echo.
echo === Usage ===
echo For YOUR browser:
echo   Set proxy to 127.0.0.1:8080
echo.
echo For WiFi devices (mobile, TV):
echo   Set this laptop IP as proxy in router
echo   OR set manually per device
echo.
echo === IP via Studio ==="
curl -s --max-time 10 http://127.0.0.1:9090/ 2>&1
echo ""
echo === IP via Tunnel ==="
curl -s --max-time 15 -x "http://127.0.0.1:8080" "http://ifconfig.me/ip" 2>&1
echo ""
echo ========================================
pause
