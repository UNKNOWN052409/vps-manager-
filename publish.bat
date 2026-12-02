@echo off
REM publish.bat — Publish @omega-vps/fabric to npm
REM Run this after: npm login

cd /d "%~dp0"

REM 1. Build Go binaries
echo === Building Go binaries ===
cd nexus
go build -o ..\npm-package\nexus-fabric.exe .\cmd\fabric\
go build -o ..\npm-package\nexus-server.exe .\cmd\server\
cd ..\sentry
go build -o ..\npm-package\sentry-agent.exe .\cmd\agent\
cd ..

REM 2. Verify
echo === Verifying ===
dir npm-package\nexus-fabric.exe npm-package\nexus-server.exe npm-package\sentry-agent.exe

REM 3. Test
cd npm-package
node bin\fabric.js --help
cd ..

REM 4. Publish
echo === Publishing to npm ===
cd npm-package
npm publish --access public
cd ..

echo === Done! ===
echo Users can now run: npm install -g @omega-vps/fabric
