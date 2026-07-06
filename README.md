# Fabric by Fancide — Universal Compute OS

Fabric turns scattered compute into one intent-driven runtime.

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

## Current Working Foundation

- Outbound WebSocket/HTTPS Cell connection
- Core health endpoint and live Cell registry
- CLI/TUI for connected compute
- Remote command execution through connected Cells
- Signed invite codes with no embedded join token
- One-time invite redemption with persistent used-invite storage
- Core-served repo-less installer: `curl https://core/i/<invite> | bash`
- Recovery invite minted during redemption for wipe-prone providers
- Cloudflare tunnel support for exposing a Core

---

## Quick Start

### Start a Core with a permanent Fabric Link

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh \
  | bash -s -- --serve --domain core.example.com --link main
```

Fabric saves the tunnel profile locally. On restart, the same `--link main` profile
reloads the same Cloudflare named tunnel and the same public domain.

For 9router-style stable links over rotating quick tunnels, deploy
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

Provider-specific startup commands for Zo Computer, Render, Docker, Windows, and generic VPS are in [`CONNECT-COMMANDS.md`](CONNECT-COMMANDS.md).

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
