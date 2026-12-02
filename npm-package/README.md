# Fabric CLI — Universal Compute OS

```bash
npm install -g @omega-vps/fabric
```

## Usage

```
fabric --help

  fabric connect <url> <token> [port]   Generate connect kit
  fabric server [--port N]              Start Core server
  fabric agent --name <id> --server     Start Cell agent
  fabric <command>                      Pass through to Fabric CLI
```

### Connect to a Nexus Core

```bash
fabric connect https://my-core.example.com my-token-123 9090
# → Generates fabric-connect-kit/ with proxy scripts
# → Then start proxy:
fabric proxy --listen 127.0.0.1:9090 --url https://my-core.example.com --token my-token-123
```

### Run commands on the mesh

```bash
fabric run "nvidia-smi" --gpu
fabric blueprint list
fabric status
```

## What's included

| Binary | Purpose |
|--------|---------|
| `nexus-fabric.exe` | Fabric CLI (run, blueprint, proxy, connect) |
| `nexus-server.exe` | Nexus Core server |
| `sentry-agent.exe` | Cell agent (connects to Core) |
