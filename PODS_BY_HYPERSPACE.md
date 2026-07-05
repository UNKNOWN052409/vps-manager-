# Pods by Hyperspace — Reference Notes for OmegaVPS Mesh

Source studied: `https://github.com/hyperspaceai/agi.git`

Clone note: repo contains large LFS model files, so it was inspected with LFS disabled / sparse checkout. Temp repo was deleted after extracting understanding.

---

## Core Idea

Hyperspace **Pods** are private AI clusters:

> A small group pools machines into one shared mesh. Everyone installs a CLI, one person creates a pod, shares an invite, and all machines form a private compute cluster.

The UX is simple:

```bash
hyperspace pod create "my-lab"
hyperspace pod invite
hyperspace pod join <invite-code>
hyperspace pod members
hyperspace pod models
```

This is the exact direction OmegaVPS should follow:

```bash
omegavps mesh create
omegavps mesh invite
omegavps mesh join <invite>
omegavps nodes
omegavps exec <node> "cmd"
```

---

## How Hyperspace Pods Work

### 1. CLI-first install

Install command:

```bash
curl -fsSL https://agents.hyper.space/api/install | bash
```

The installer:

- Detects hardware
- Installs CLI/daemon
- Starts background node
- Auto-starts on boot
- Exposes local API

OmegaVPS equivalent:

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash
```

Expected OmegaVPS behavior:

- Detect OS/arch
- Install `sentry-agent`
- Install `omegavps` CLI
- Create or join mesh
- Start watchdog
- Start Cloudflare tunnel if creating mesh
- Persist config

---

### 2. Private Pod / Mesh

Hyperspace has pod lifecycle:

```bash
hyperspace pod create <name>
hyperspace pod invite
hyperspace pod join <invite-code-or-url>
hyperspace pod leave
hyperspace pod status
hyperspace pod members
```

OmegaVPS should expose:

```bash
omegavps mesh create <name>
omegavps mesh invite
omegavps mesh join <invite-url>
omegavps mesh leave
omegavps mesh status
omegavps mesh members
```

Backend idea:

- `mesh create` starts local Nexus
- creates user's own Cloudflare named tunnel/domain
- saves mesh ID + token + tunnel URL
- invite encodes Nexus URL + token + role + expiry
- joining machine installs sentry and connects outbound

---

### 3. Every user gets their own Cloudflare domain

This solves the biggest weakness of temporary `trycloudflare.com` URLs.

Target production flow:

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- --serve
```

Then installer should:

1. Install Nexus locally
2. Install Cloudflared
3. Ask/login to Cloudflare if needed
4. Create named tunnel
5. Bind stable domain/subdomain
6. Store it in mesh config
7. Print invite command

Example output:

```bash
Mesh ready: my-lab
Nexus URL: https://my-lab.user-domain.com
Invite:
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- join hsi_v1.xxx.yyy
```

For friends/VPS:

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- join hsi_v1.xxx.yyy
```

---

## Hyperspace Pod Features Worth Copying

### A. Invite system

Hyperspace supports:

```bash
hyperspace pod invite --role member --ttl 24h --max-uses 5
```

OmegaVPS should support:

```bash
omegavps mesh invite --role admin|member|viewer --ttl 24h --max-uses 1
```

Invite should contain:

- mesh ID
- Nexus URL
- join token
- role
- expiry
- max uses
- optional node group

Format idea:

```text
ovps_v1.<base64-json>.<signature>
```

---

### B. Members/resources view

Hyperspace:

```bash
hyperspace pod members
hyperspace pod resources
```

OmegaVPS:

```bash
omegavps nodes
omegavps resources
```

Show:

- node ID
- online/offline
- CPU/RAM/disk
- uptime
- OS/distro
- public/private IP
- connected services
- last seen

---

### C. OpenAI-compatible API pattern

Hyperspace exposes local API:

```text
http://localhost:8080/v1/chat/completions
```

OmegaVPS equivalent should expose:

```text
http://localhost:9092/api/nodes/exec
http://localhost:9092/api/nodes
http://localhost:9092/api/files/upload
http://localhost:9092/api/tunnels
```

For developer UX, make it scriptable and stable.

---

### D. API keys and budgets

Hyperspace has pod keys:

```bash
hyperspace pod keys create --name dev-key --rpm 60 --daily-limit 500
```

OmegaVPS should add:

```bash
omegavps keys create --name ci --scope exec:read --nodes prod-* --ttl 7d
omegavps keys list
omegavps keys revoke <id>
```

Needed for production:

- per-node permissions
- per-command allowlist
- rate limits
- audit logs
- expiry

---

### E. Capsule / backup

Hyperspace Pod Capsule is a portable encrypted `.tar.gz` of pod state.

OmegaVPS should support:

```bash
omegavps mesh export --out mesh.tar.gz --encrypt
omegavps mesh import mesh.tar.gz
```

Export contains:

- mesh config
- Nexus state
- node registry
- roles/tokens
- tunnel config metadata
- not raw private keys unless encrypted

---

### F. Coordinator / Raft idea

Hyperspace local pod mode mentions Raft coordinator.

OmegaVPS can start simpler:

- single Nexus = primary
- SQLite registry
- optional backup export

Then production later:

- multi-Nexus HA
- Raft or LiteFS-style replication
- leader election
- failover tunnel/domain

---

## What OmegaVPS Should NOT Copy Yet

Hyperspace has very advanced features:

- model sharding
- distributed inference
- treasury
- federation
- blockchain/payment channels
- MCP with 82 tools

OmegaVPS should not copy all of this now.

Priority should be:

1. Reliable mesh creation
2. Stable Cloudflare named tunnel/domain
3. Secure joining
4. SSH replacement commands
5. File transfer
6. Audit logs
7. API keys/RBAC
8. Production watchdog

---

## Recommended OmegaVPS Single-Command UX

### Create mesh

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- --serve
```

Should do:

- install Nexus
- install CLI
- start local sentry too
- create Cloudflare tunnel/domain
- generate owner token
- print invite command

### Join mesh

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- join <invite>
```

Should do:

- install sentry-agent
- validate invite
- connect outbound to Nexus
- install as service
- start watchdog

### Use mesh

```bash
omegavps
omegavps nodes
omegavps exec <node> "uname -a"
omegavps shell <node>
omegavps cp file.txt <node>:/tmp/file.txt
```

---

## Production Readiness Checklist Inspired by Hyperspace

Before calling OmegaVPS production-grade:

- [ ] Stable Cloudflare named tunnel per mesh owner
- [ ] Signed binaries or SHA256 verification
- [ ] Invite tokens signed and expiring
- [ ] No default `SENTRY_EXEC_WHITELIST=*` for production
- [ ] RBAC: owner/admin/member/viewer
- [ ] Audit log for every command
- [ ] File transfer support
- [ ] Node uninstall command
- [ ] Token rotation
- [ ] Dashboard auth
- [ ] Health checks + auto-reconnect
- [ ] Backup/export/import mesh capsule
- [ ] CI release builds for Linux/macOS/Windows

---

## Direct Lesson

Hyperspace wins because the product model is simple:

> Install CLI → create pod → invite members → shared private cluster.

OmegaVPS should become:

> Install one command → create mesh → every VPS joins outbound → SSH replacement from anywhere.

The most important UX rule:

**Never make users think about IPs, SSH ports, firewall rules, or reverse proxy details.**

They should only see:

```bash
omegavps mesh create
omegavps mesh invite
omegavps exec node "cmd"
```
