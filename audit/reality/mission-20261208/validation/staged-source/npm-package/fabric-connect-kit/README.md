# Fabric Connect Kit

Generated: 2026-07-09T09:04:03.320Z
Server: https://nexus.example.com
Port: 9090

## Usage

### Windows
```powershell
# Enable proxy
powershell -ExecutionPolicy Bypass -File enable-proxy.ps1

# Then start proxy
fabric proxy --listen 127.0.0.1:9090 --url https://nexus.example.com --token my-secret-token-456

# Disable proxy when done
powershell -ExecutionPolicy Bypass -File disable-proxy.ps1
```

### Linux / macOS
```bash
# Enable proxy
source ./connect.sh

# Start proxy
fabric proxy --listen 127.0.0.1:9090 --url https://nexus.example.com --token my-secret-token-456

# Disconnect
source ./disconnect.sh
```

### Test connection
```bash
curl -x http://127.0.0.1:9090 https://api.ipify.org
```
