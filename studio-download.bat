@echo off
setlocal enabledelayedexpansion

set TUNNEL_URL=https://appointments-customise-english-theology.trycloudflare.com
set DOWNLOAD_URL=%1
set FILENAME=%2

if "%DOWNLOAD_URL%"=="" (
    echo ========================================
    echo   STUDIO TUNNEL DOWNLOADER
    echo ========================================
    echo.
    echo Usage: studio-download ^<url^> [filename]
    echo.
    echo Examples:
    echo   studio-download https://example.com/file.zip myfile.zip
    echo   studio-download https://ifconfig.me/ip
    echo.
    echo Current Tunnel: %TUNNEL_URL%
    echo.
    pause
    exit /b
)

if "%FILENAME%"=="" (
    for %%f in ("%DOWNLOAD_URL%") do set FILENAME=%%~nxf
)

echo Downloading: %DOWNLOAD_URL%
echo Through: %TUNNEL_URL%
echo To: %FILENAME%
echo.

curl -s -o "%FILENAME%" "%TUNNEL_URL%/fetch?url=%DOWNLOAD_URL%"
if %errorlevel% equ 0 (
    echo [✓] Download complete: %FILENAME%
    dir "%FILENAME%"
) else (
    echo [✗] Download failed
)
pause
