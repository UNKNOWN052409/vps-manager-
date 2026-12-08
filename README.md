# Fabric by Fancide — Universal Compute OS

Fabric turns scattered compute into one intent-driven runtime.

Current engine contracts are declared in [`nexus/internal/fabrickernel/kernel.go`](nexus/internal/fabrickernel/kernel.go).

Install one binary on anything you own or can run code on — cloud servers, home PCs,
managed sandboxes, notebooks, old laptops, Raspberry Pis, spot instances — and Fabric
builds a live capability graph across them.

Then you ask for an outcome:

```bash
fabric run train.py --budget 8 --deadline "8 AM"
```

Fabric decides where and how to run it.

> Compatibility note: the current installer and binaries still use legacy filenames
> like `omegavps.sh`, `nexus-server`, and `sentry-agent` while the product language
> moves to Fabric.

---

## Vocabulary

| Fabric term | Meaning |
|---|---|
| **Core** | The control brain: invite gate, capability map, execution broker |
| **Cell** | Any joined compute surface: server, laptop, notebook, sandbox, GPU host |
| **Weave** | A trusted group of Cells |
| **Reservoir** | Pooled CPU, RAM, GPU, disk, bandwidth, and locality |
| **Pulse** | Live health/capability signal from a Cell |
| **Intent** | Outcome + constraints, e.g. budget/deadline/GPU/data locality |
| **Blueprint** | Reusable work definition |
| **Thread** | A running execution derived from an Intent |
| **Trace** | Audit trail of placement, execution, recovery, and result |

---

## Current Verified Foundation

The descriptions below are capability documentation. Fresh validation evidence is recorded in [`audit/context/report.md`](audit/context/report.md).

- Outbound WebSocket/HTTPS Cell connection
- Core health endpoint and live Cell registry
- CLI/TUI surfaces for connected compute
- Remote command execution through connected Cells when the Cell permits the command
- Signed invite codes with no embedded join token
- One-time invite redemption with persistent used-invite storage
- Core-served repo-less installer: `curl https://core/i/<invite> | bash`
- Recovery invite minted during redemption for wipe-prone providers
- Cloudflare tunnel support for exposing a Core

Current partial/not-complete areas are tracked in [`STATUS.md`](STATUS.md). Do not treat roadmap/product examples as complete unless STATUS marks them verified.

---

## Quick Start

### Start a Core with a permanent Fabric Link

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh \
  | bash -s -- --serve --domain core.example.com --link main
```

Fabric saves the tunnel profile locally. On restart, the same `--link main` profile
reloads the same Cloudflare named tunnel and the same public domain.

`infra/cloudflare/fabric-link-worker.js` to a wildcard Cloudflare Worker domain, then run:

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh \
  | bash -s -- --serve --quick-tunnel \
      --relay-url https://links.example.com \
      --relay-secret "$RELAY_REGISTER_TOKEN"
```

Fabric saves a short ID locally and gives you `https://r<id>.links.example.com`.
On every restart, the underlying trycloudflare URL may change, but Fabric re-registers
it with the relay, so the public URL remains the same.

The Core prints a signed one-time invite and a repo-less join command.

Provider-specific startup commands for Zo Computer, Render, Docker, Windows, generic VPS, and ultra-light Micro Cells are in [`CONNECT-COMMANDS.md`](CONNECT-COMMANDS.md).

Check runtime readiness and Fabric OS pillars:

```bash
fabric status
fabric kernel
fabric intelligence
fabric autonomy
```

### Join a Cell

```bash
curl -fsSL https://core.example.com/i/ovps1... | bash
```

or with the GitHub fallback installer:

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- join ovps1...
```

### Recovery after provider wipe

During join, Fabric receives a fresh recovery invite from the Core and writes a
provider startup command. Put that command into the provider's startup/user-data box.
If the disk is wiped later, the provider boot command rejoins the Cell.

---

## Security Model

Invites are signed claims, not credentials.

```text
ovps1.<base64url(claim)>.<base64url(hmac_sha256(claim))>
```

The claim contains:

```text
nexus=<core>|group=<weave>|role=<role>|expires=<unix>|uid=<random>
```

Properties:

- No join token inside invite codes
- Unsigned invites rejected
- Legacy token-bearing invites rejected
- Invite redemption is one-time
- Used invite IDs are persisted by the Core
- Join token is returned only after redemption
- Recovery invite is freshly minted after redemption

---

## ⚡ Command Policies & Per-Cell Allowlists

> Status: **partial**. The enforcer exists and `/api/nodes/exec` calls it, but role identity for bearer-token API requests and guest allow/deny precedence need fixes before this is production-ready. See `STATUS.md`.

### Role-Based Command Policies

Every user role has a predefined command allowlist in code, but the documented behavior below is the target behavior until the API role-resolution gaps are fixed:

| Role | Can Run | Blocked |
|------|---------|---------|
| **Admin** | Any command | Nothing |
| **Member** | `ls`, `cat`, `python*`, `docker ps`, `git status`, etc. | `rm -rf`, `reboot`, `kill -9`, `mkfs*`, `dd` |
| **Guest** | `ls`, `cat`, `top`, `ps`, `uptime`, `whoami` | Everything else |

### Per-Cell Command Allowlists

Each Cell can have its own command allowlist for extra security:

```bash
# Block everything on gpu-01 except python + nvidia-smi
POST /api/policies/commands/cell
{"cell_id": "gpu-01", "allowed": ["python*", "nvidia-smi"], "block_all": false}

# Dry-run check
POST /api/policies/commands/check
{"role": "member", "cell_id": "gpu-01", "command": "rm -rf /"}

# Response → {"allowed": false, "reason": "command denied by role member policy"}
```

Policy enforcement is intended to happen **before** the command reaches the target Cell. Current server code calls the policy enforcer before dispatch, session bearer tokens bind to the caller's user label/role, role/cell policy edits persist in SQLite, and the Cell also has its own exec whitelist. The legacy `NEXUS_AUTH_TOKEN` remains an explicit admin token.

### Policy Management API

```bash
GET  /api/policies/commands           # List all policies + cell allowlists
POST /api/policies/commands           # Set/update a role policy
GET  /api/policies/commands/cell?cell_id=gpu-01  # Get cell allowlist
POST /api/policies/commands/cell      # Set cell allowlist
POST /api/policies/commands/check     # Dry-run authorization check
```

---

## 🎟️ Invite Max-Use & Slot-Based Resource Limits

> Status: **implemented with remaining hardening**. Max-use and per-invite slot limits are persisted/enforced with tests, including concurrent redemption inside one Core process. Remaining work: multi-Core/cluster redemption tests and broader E2E coverage.

### Default Slot Limits

| Resource Type | Global Limit | Same-Company Limit |
|--------------|-------------|-------------------|
| `free` | 20 slots | 2 |
| `ssh_vps` | 10 slots | 2 |
| `vps_small` (<1 core) | 10 slots | 2 |
| `vps_large` (>1 core) | 10 slots | 2 |
| `notebook` | 5 slots | 2 |

**Same-company detection**: If two Cells come from the same provider (e.g., Render × 2), only 2 slots are allowed. Different providers = no limit.

### Creating Scoped Invites

```bash
POST /api/invites/create
{
  "label": "team-beta",
  "max_uses": 5,
  "expiry": "72h",
  "slots": {"free": 20, "notebook": 5}
}
```

### Redeeming a Slot

```bash
POST /api/invites/redeem-slot
{
  "token": "abc123...",
  "cell_id": "cell-render-42",
  "company": "render",
  "resource_type": "free"
}
```

### Slot Status

```bash
GET /api/invites/slots        # Quota usage per resource type
GET /api/invites/slots/usage  # Detailed usage records
```

Example response:

```json
{
  "free": {"used": 3, "limit": 20, "free": 17},
  "notebook": {"used": 1, "limit": 5, "free": 4},
  "total_used": 4,
  "total_limit": 55
}
```

---

## 🔒 Signed Release Binaries

Every release is accompanied by **SHA256 checksums** and optional **GPG signatures**.

### Building a Release

```bash
# Local: build all + checksums
./scripts/release.sh

# Local: build + checksums + GPG sign
GPG_KEY_ID="your@email.com" ./scripts/release.sh --sign

# Full release: build + sign + git tag + push
GPG_KEY_ID="your@email.com" ./scripts/release.sh --publish
```

### Build Output (`./dist/`)

```
fabric-linux-amd64          + .sha256
fabric-linux-arm64          + .sha256
fabric-darwin-amd64         + .sha256
fabric-darwin-arm64         + .sha256
fabric-windows-amd64.exe    + .sha256
nexus-server-linux-amd64    + .sha256
nexus-server-windows-amd64.exe
sentry-agent-linux-amd64    + .sha256
sentry-agent-linux-arm64    + .sha256
sha256sums.txt              (all checksums in one file)
SHA256SUMS.txt.asc          (GPG-detached signature)
```

### CI/CD Auto-Release

Tag `v*` on GitHub triggers the [release workflow](.github/workflows/release.yml):

1. `go vet ./...` — zero warnings check
2. Build all 9 binaries cross-platform
3. Generate SHA256 checksums
4. GPG sign the checksums file
5. Create GitHub Release with binaries + signature

### Verification

```bash
# Verify a single binary
sha256sum -c fabric-linux-amd64.sha256

# Verify the signed checksums file
gpg --verify SHA256SUMS.txt.asc SHA256SUMS.txt
sha256sum -c SHA256SUMS.txt
```

---

## Product Direction

Fabric is moving from manual compute connection toward intent-driven execution:

```bash
fabric run train.py
fabric run "fine tune llama" --budget 8 --deadline "8 AM"
fabric open notebook --gpu best --max-cost 2/hr
fabric publish api ./server --latency low
```

The long-term goal: users never need to think about provider, IP, SSH, region,
cluster, scheduler, or runtime. They state the outcome; Fabric resolves the graph.

---

## Changelog

See [CHANGELOG.md](./CHANGELOG.md) for the full release history, new runtime
packages, API endpoints, and repository cleanup records.
