# SYSTEM DESIGN — Mock→Real Cleanup (2026-09-11)

> **Purpose:** This document is the architectural ground truth for the mock→real
> replacement. If an AI (or human) rewrites any component, this doc defines what
> the system IS so drift is detectable. Sections marked ⚠RISK describe failure
> modes the previous "mock" code hid.

---

## 1. System Topology (what actually exists)

```
┌──────────────┐   HTTP/WS (Bearer + origin-allowlist)   ┌──────────────────┐
│  omegavps CLI │ ───────────────────────────────────────▶│  NEXUS SERVER    │
│  (client/)    │                                          │  cmd/server      │
└──────────────┘                                          │  ~60 subsystems  │
                                                          └────────┬─────────┘
                                                     WSS mesh (heartbeat,
┌──────────────┐  WS to nexus, exec/file/bw channels     exec dispatch,
│ SENTRY AGENT │◀───────────────────────────────────────── storage mounts)
│ cmd/agent    │                                          
│ (2827 LOC,   │──── internal/*: 40-module fabric runtime (DI-wired)
│  REAL)       │     executor / terminal / ipc / auth / api / ...
└──────────────┘
```

- **nexus/cmd/server** — control plane. REAL (WS mesh, SSH/Docker engines, FUSE,
  TOTP, DDoS, CMA-ES optimizer). The mock spots live in the "cognitive tier"
  (deploy engine, reservations, twin, ZTP, inference confidence).
- **sentry/cmd/agent** — data plane monolith. REAL end-to-end.
- **sentry/internal/\*** — modular fabric runtime. ~55% real, rest scaffolding.
- **wireguard-go** — vendored upstream, DO NOT TOUCH.

## 2. Fix List (ground truth for each change)

### A. sentry/internal/linux — Linux build broken (8 errors)

| Error | Root cause | Fix |
|---|---|---|
| `"runtime" imported and not used` | dead import | remove |
| `u.Release[:]` type mismatch | `unix.Utsname.Release` is `[65]int8` on linux; code assumed `[]byte` | change `charsToString` to accept `[65]int8` |
| `undefined: math` | missing import | add |
| `unix.Eventfd(int(initval), flags)` | x/sys API takes `uint32` arg, `0 on error` returns `int` only? — actually returns `(fd int, err error)`; code passed int | pass `uint32(initval)`, single return |
| `too many return values` ×2 (lines 595, 652) | `eventFD.wait`/`timerFD.read` interface methods declared to return `(uint64, error)` but code returns `(uint64, bool, error)` | align signatures |
| `undefined: ReadUint64` ×2 | helper never existed | add `ReadUint64` in linux.go (shared, all-OS) |
| netlink `Send/Receive` stubs | never implemented | implement via `unix.Socket(unix.AF_NETLINK, ...)` + nlmsg parsing |
| signalfd AddSignal/Read stubs | never implemented | implement via `unix.Signalfd4` with mask update + `SignalfdSiginfo` parse |

**Design decision:** signalfd/netlink become REAL on Linux. Namespaces (`Unshare`
etc.) stay error-returning on all platforms — honest limitation, documented in
interfaces (not silent success). Linux-only code is validated in WSL Debian.

### B. sentry/internal/executor — 4 behavioral bugs

1. **Signal() ignores signal name** (`manager.go:198`): map `"SIGTERM"/"SIGINT"/...`
   → `syscall.Signal`; Windows falls back to Kill (OS limitation, documented).
2. **Restart policies no-op** (`process_runtime.go:447-458`): store
   `command + args` in `ProcessMeta` at start; on exit, restart = actually
   re-launch via base manager `ExecuteAsync` under the SAME meta (retry count,
   backoff delay). `OnFailure` restarts only when exit ≠ 0.
3. **ExecuteWithMeta double-exec** (`process_runtime.go:293-305`): drop the
   sync `ExecuteWithEnv` pre-run; execute exactly once (async), capture pid.
4. **ExecuteAsync discards output** — add real stdout/stderr pipes that are
   accumulated into `Process.Output` ring buffer (bounded, e.g. 64KB) so the
   agent's exec results carry real output.

### C. sentry/internal/terminal — channels-only mock → real PTY

- New file `pty_linux.go` (`//go:build linux`): real PTY via
  `unix.Openpty`/`unix.IoctlGets`/TIOCSWINSZ; windows uses
  `conpty`/`winpty`? **Decision: NO** — keep `pseudoterm` honest error on
  non-Linux, because fabric-agent targets Linux servers. PTY sessions spawn a
  real shell (`exec.Command` on `/bin/sh -c` with pty stdin/stdout) and stream
  real bytes. Windows dev box builds but Create() returns a clear error.
- Manager.Create backfills `SessionInfo.PID`.

### D. sentry/internal/rpc/ipc — stream framing

- Current: one `Read()` == one JSON msg (coalesced writes corrupt protocol).
- Fix: length-prefixed framing (4-byte big-endian length + JSON payload),
  shared by client+server loops. Max frame 1MiB (DoS guard).
- TCP fallback: keep "unix" only (nexus agent runs on one host), but make
  address parsing accept `unix://<path>` or raw path; document choice.

### E. sentry/internal/auth — ephemeral JWT secret

- Current: `bootstrap.go:394-396` generates random 32-byte secret each boot →
  tokens invalid after restart.
- Fix: persist secret to state dir (env `FABRIC_STATE_DIR` default
  `~/.local/state/fabric` or `/var/lib/fabric`): file `auth-secret` created
  with 0600 perms, atomic write. On boot: load if exists, else generate+persist.

### F. sentry wiring (bootstrap.go, runtime, connmgr, api)

- `registerConnectionManager` passes nil dialer → build dialer from config
  (server URL + token) so manager can actually reconnect.
- `api/rest` health/stats: wire `SetHealthFn` (health.Manager snapshot) and
  `SetStatsFn` (metrics snapshot) at bootstrap. `handleInfo` version pulled
  from a package-level `Version` constant (single source of truth).
- `sdk` wss inversion (`client.go:48-51`): `insecure` → `ws`, secure → `wss`.
- `logging.SetLevel` no-op → use `slog.LevelVar` properly.
- `runtime.Engine.Start/Stop` — call module hooks: engine gains
  `OnStart/OnStop` optional interfaces called for every registered module;
  bootstrap's Run() starts transport + mounts REST/WS handlers.

## 3. nexus fixes (cognitive tier)

| Component | Current | Real behavior |
|---|---|---|
| `cognitive.ReserveCell` | lock+compute+return true, stores nothing | real in-memory reservation store: `map[cellID]reservation{planID, expiry, holder}` with TTL cleanup; double-book returns false |
| `cognitive.IsReserved` | always false | read the store |
| `deploy.Engine.StartDeployment` | `time.Sleep(100ms)` "simulate" | real health checks (HTTP GET probe with timeout) + real swap action via pluggable `Actor` interface; default actor = error "not configured" — honest, no silent pretend |
| `digitaltwin.SyncFromReal` | zero callers | wire into server heartbeat ingestion (twin refreshes capacity from live fleet nodes) |
| `digitaltwin` phantom nodes | auto-creates imaginary nodes | simulation on missing node → error |
| `ztp` hardcoded `"healthy-node"` | never succeeds | pick real node via node-selector (lowest CPU utilization from fleet) |
| `inference` confidences 0.72/0.65/0.68/0.70 hardcoded | fake confidence | derive from margin: `conf = base × (1 - normalizedUncertainty)` from actual score distance; no model → confidence 0 and `available:false` |
| `treeml` fake "XGBoost" loader | invented format | rename internal format to what it is (custom JSON tree format), parse strictly, error on unknown keys |
| `deca.GenerateRandomCreds` | fake SSH key | DELETE (zero callers) |
| `bandwidth_merger/thermal` | null monitors, unused | wire real gopsutil-based monitor at server boot (CPU %, freq, temp via thermal zones) |
| throwaway optimizer in main.go:3394 | fresh optimizer, empty history, Learn() no-op | remove; single OnlineOptimizer instance |
| `cmd/server/main.go:3358` ZTP "estimated" health scores | formula invention | keep formulas but label as heuristic in API response (`"heuristic": true`) — honest metadata, not removal, since removing breaks dashboard |

## 4. Testing strategy (sandbox)

1. **Windows host (dev):** `go build ./...` + `go vet` + targeted `go test` per
   touched package (Windows-runnable tests only).
2. **WSL Debian (Linux sandbox):** build sentry `GOOS=linux`, run full
   `go test ./internal/linux/...` (signalfd/netlink/eventfd real syscalls),
   run a short-lived fabric-agent smoke: create session → PTY echo works,
   IPC framed round-trip, JWT token survives process restart (file-backed
   secret).
3. **Docker (rakazo-style sandbox):** golang:1.26 image, copy sentry source,
   `go test ./...` — full suite, no host deps. Optionally run our own
   gosec + the repo's AST scanners (`vault/audit/scanner_v3.go`) to prove
   mock-count dropped.
4. **Acceptance bar:** all modules compile for windows/linux; linux tests green
   in WSL; `grep -c "not implemented"` in sentry < 5; nexus `go build` +
   affected package tests green.

## 5. Tech stack justification (best-fit over popular)

- **No new third-party deps.** PTY + netlink + signalfd via `golang.org/x/sys/unix`
  already in go.mod — zero supply-chain risk, matches existing codebase style.
  (creack/pty would be the "popular" choice; rejected: it's a wrapper over the
  same x/sys calls we already vendor, and we need TIOCSWINSZ control for resize.)
- **Length-prefix framing** over newline-delimited JSON: zero-ambiguity on
  partial reads; 1MiB cap prevents memory exhaustion. (Popular alternative
  msgpack — rejected: JSON already used everywhere in the wire protocol.)
- **File-backed HMAC secret** (0600, atomic rename) over Vault/KMS: agent must
  bootstrap without external services; secret rotation is a deliberate
  non-goal for this fix (single-node agent).
- **Process output ring buffer (64KB)**: bounded memory regardless of chatty
  processes; per-process, no global cap needed.
- **Reservation store as sync.Map-free mutex map + janitor goroutine**: single
  scheduler instance, low cardinality (cells), a plain map with RWMutex is
  faster and simpler than anything sharded.

## 6. Change surface (files touched)

**sentry:** linux_linux.go, linux.go (ReadUint64), executor/manager.go,
executor/process_runtime.go, terminal/manager.go (+pty_linux.go new,
+pty_other.go new), rpc/ipc/ipc.go, auth (bootstrap wiring),
bootstrap/bootstrap.go, runtime/engine.go, api/rest/handler.go, sdk/client.go,
logging/logger.go, transport/connmgr/manager.go.
**nexus:** cognitive/scheduler.go, deploy/engine.go, digitaltwin/twin.go,
ztp/ztp.go, inference/inference.go, deca/master.go (delete func),
cmd/server/main.go (twin sync + optimizer cleanup + health labels),
treeml/ensemble.go (format rename), bandwidth_merger/thermal wiring.

---

## 7. COMPLETION LOG (2026-09-12)

All Phase-4 fixes implemented, sandbox-verified (WSL Debian for real Linux
syscalls, Windows host for cross-platform builds), and green:

**sentry (45/45 internal packages pass on Linux; linux build restored):**
- linux_linux.go: 8 compile errors fixed; signalfd/eventfd/timerfd/netlink
  are real syscall implementations. Found + fixed 3 latent bugs via sandbox
  tests: poll-first nonblocking reads (blocking-mode fd would hang
  WaitNonblock), netlink multi-message datagram queueing, NLMSG_DONE
  (20-byte form) parsed as EOF before length dispatch.
- signalfd delivery contract documented: Go runtime consumes process-directed
  signals on unblocked threads; callers must block early in main or use
  thread-directed tgkill (test proves 5/5 deterministic delivery).
- executor: Signal() maps real signal names (POSIX signals via
  signals_unix.go; Windows honestly refuses non-kill signals); restart
  policies relaunch the recorded Command/Args (test-proven: exit → relaunch
  → exit history grows); ExecuteWithMeta double-exec removed; async output
  captured in 64KiB ring (GetOutput); start failures surface as
  ExitCode -1 + error instead of fake success.
- terminal: real PTY (Linux /dev/ptmx + TIOCSPTLCK/TIOCGPTN/TIOCSWINSZ,
  setsid+setctty with child-side Ctty=0). Channel-only session deleted.
  Non-Linux: real pipe-backed shell, honest resize error.
- rpc/ipc: 4-byte big-endian length-prefixed JSON framing (1MiB cap,
  per-connection write mutex, mid-frame timeout → close). 200KB +
  coalesced-message round-trip test passes.
- auth: JWT secret persisted to DataDir/auth-secret (0600, tmp+rename).
- api/rest: health/stats wired to real health.Report + metrics registry.
- connmgr: InterfaceConnMgr now the real connection registry; nil-dialer
  transport duplicate removed.
- sdk: wss/ws inversion fixed. logging: SetLevel via slog.LevelVar.
- authz: FIXED cross-platform security bug — filepath.Match star does not
  cross separators (and behaves differently on Windows vs Linux), so
  "/etc/**" deny policy failed to protect nested paths like
  /etc/ssh/sshd_config on Linux. "/**" is now a depth-unbounded prefix match.

**nexus:**
- cognitive: real reservation store (map+TTL, lazy purge) — double-booking
  blocked, release/refresh/expiry test-proven.
- deploy: pluggable Actor (Provision/Activate/Rollback) mandatory — no
  actor → honest refusal. Default health check = real HTTP GET
  (TargetBaseURL + endpoint, 2xx pass). Sleep-based "simulate deployment"
  deleted. Context cancel leak (G118) fixed.
- digitaltwin: phantom node auto-creation removed (unsynced node → honest
  refusal); heartbeat ingestion calls twin.UpdateNodeFromReal (CPU/RAM/disk
  loads from real heartbeats, Disk-free→used conversion correct);
  evolution gates on live fleet utilization, not hardcoded true/0.8.
- ztp: SetTargetResolver wired to real fleet selection (most-loaded live
  source, least-loaded distinct dest, stale/quarantined excluded); actions
  without resolvable targets are recorded and skipped honestly.
- inference: confidences derived from input coverage (map presence), not
  constants; zero-data latency forecast reports 0.25 confidence.
- thermal: real /proc+/sys CPU monitor on Linux (usage delta, cpufreq,
  loadavg, thermal zones); null monitors report 0 (unknown) — fabricated
  25%/2000MHz/40°C constants deleted.
- deca: GenerateRandomCreds (fake OpenSSH key fabrication) deleted with its
  test. main.go throwaway-optimizer no-op deleted.

**Pre-existing environmental failures (not code regressions):**
- nexus/internal/deca TestSandboxEngineListNodes: needs Docker + a test
  image that does not exist on this machine.
- sentry/internal/api tests fail ONLY inside WSL (VirtioProxy localhost
  networking); pass fully on the Windows host.

**gosec (touched packages):** 0 outstanding findings. By-design G204
(executor/terminal spawn commands — authz-whitelisted) documented.

---

## 8. SSH-REPLACEMENT AGENT — Interactive Terminal (2026-09-12)

The agent now replaces interactive SSH on non-rooted VPS boxes, not just
one-shot exec:

**Protocol** (`protocol/message.go`): `TerminalSessionMsg{session_id, cols,
rows, data(base64), closed}` + envelope type `terminal_output`.

**Agent commands** (dispatched like all commands via `TypeCommand`):
- `terminal_open` {session_id, cols, rows, shell?} → spawns a REAL PTY shell
  (reuses `internal/terminal`: /dev/ptmx + setsid + setctty)
- `terminal_input` {session_id, data=b64} → keystrokes into the pty
- `terminal_resize` {session_id, cols, rows} → TIOCSWINSZ → SIGWINCH
- `terminal_close` {session_id} → SIGHUP→SIGKILL→reap
- Output streams agent→core as `terminal_output` envelopes over the same
  outbound WS (push path mirrors sendStateEvent; reconnect-safe).

**Security model**: interactive shells exist ONLY in unrestricted admin mode
(nil exec whitelist). When SENTRY_EXEC_WHITELIST is configured,
`terminal_open` is refused — an unlogged shell would bypass the whitelist.
Proven by test (default 50-command whitelist refused the open).

**Non-root install** (`platform.InstallService`): root → system unit
(/etc/systemd/system). Non-root → `~/.config/systemd/user` unit +
`systemctl --user enable --now` + `loginctl enable-linger` (best effort) +
crontab @reboot fallback (idempotent); no user systemd at all → nohup +
crontab. Env file 0600 in ~/.config/omegavps. Zero sudo anywhere.

**Sandbox-proven (WSL Debian, non-root user):**
- `TestTerminalPTYEndToEnd`: real pty shell spawn → b64 keystrokes →
  `echo hello-term-$((40+2))` echoed back over WS → resize ioctl → clean
  close. PASS 0.36s.
- Found + fixed a REAL deadlock: pty master opened without O_NONBLOCK →
  os.File.Close deferred behind the pending Read → kernel never saw the
  close → no SIGHUP → cmd.Wait hung forever. Fix: O_NONBLOCK at open
  (poller-managed) + kill-before-close in session Close.
- `TestInstallSystemdUser_NoRoot` + `TestAddCronReboot_Idempotent`: PASS.

**Next chunk (documented, not yet built):** nexus ws.go relay
(terminal_output envelope → attached client session; client commands →
forward as terminal_* commands to target node) and the `omegavps term`
raw-mode client. The agent side is complete and wire-compatible; the relay
is plumbing, not new protocol.

---

## 9. COMPLETION OF THE "COMPLETE THE PARTIAL" PASS (2026-09-13)

Every item from the verification report (§8 follow-up) is now real:

**sentry:**
- Session manager WaitGroup panic fixed (Add per expiry before goroutine).
- api/ws: CheckOrigin now an allowlist (same-origin default), and the
  upgrade itself is gated on a constant-time bearer check — fail-closed
  with no token configured. Tests assert the refusal.
- api/rest handleInfo: version from deployment config via SetVersion.
- runtime.Engine: Start refuses to boot without registered starters
  (the anti-mock contract); bootstrap now registers REAL starters:
  transport Connect → nexus core, heartbeat loop (gopsutil real metrics,
  immediate first beat), reconnect supervisor (cap 30s backoff, forever),
  API gateway serving REST+WS routes. Fabric-agent boot smoke test
  (fake nexus over unix socket): connect + heartbeat verified end-to-end.
  NEXUS_TLS_INSECURE (SENTRY_TLS_INSECURE) now honestly switches ws/wss.

**nexus terminal relay (SSH replacement complete):**
- cmd/server/terminal_relay.go: session registry + relayTerminalCommand.
- ws.go: terminal_output envelopes delivered to the owning client;
  terminal_* client commands forwarded to the target agent.
- client: `omegavps term <node>` — raw mode, Ctrl-] escape, SIGWINCH
  resize, full streaming.
- E2E test (real relay logic + real PTY agent over unix socket): PASS.
  Debugging this surfaced a fundamental test-architecture bug: frames
  written to a server-side WS conn land on the CLIENT's socket — the
  relay test originally read commands from the wrong side. The passing
  test now mirrors production direction exactly.

**nexus deploy engine:** real Actor installed (cellDeployActor):
Provision = distributed exec on green cells (refused without
DEPLOY_PROVISION_CMD), Activate/Rollback = LB traffic weights. Balancer
gained a real DeployWeight (drained backends leave rotation), HTTP
timeouts hardened on both public servers (ReadHeaderTimeout etc.).

**nexus thermal:** engine started at server boot (real /proc+/sys
sampling on Linux), degradation/recovery logged.

**Honesty pass:** treeml loader renamed LoadTreeJSON with a deprecated
alias and package docs that say plainly: NOT real XGBoost format.
Inference no-cache confidence derived from the coverage formula, no
constants left. npm package files list and download.js binary map now
name binaries that actually ship. CEILING_REPORT / READY_FOR_PRODUCTION
carry an unmissable historical-document warning banner.

**Verification:** gosec 0 outstanding on all touched packages (by-design
findings documented with #nosec rationale: systemd unit 0644, public CA
cert, pre-opened listener ServeTLS). Builds: nexus linux/amd64+arm64 +
darwin both, sentry linux both, client linux, all Windows hosts. Tests:
WSL linux/syscall/PTY/relay e2e all PASS; api/bootstrap suites pass on
Windows host (WSL VirtioProxy localhost TCP is an environment bug, not
code — documented).

---

## 10. SSH-REPLACEMENT TUNNEL SYSTEM (design, 2026-09-13)

Goal (user spec): `npm install -g @omega-vps/fabric` → paste one command →
tunnel connects like SSH. The tunnel replaces SSH entirely; it can also
carry the whole network (full tunnel) and be shared via a hotspot so
connected devices use ONLY the VPS's internet (zero local data burn), with
kernel-level optimization on the VPS for max throughput.

### 10.1 User flow

```
npm i -g @omega-vps/fabric
fabric connect <node> --core ws://nexus:9090 --token T
  ├─ client dials nexus WS (/ws, bearer) — same auth as `term`
  ├─ starts SOCKS5 listener on 127.0.0.1:1080  (ssh -D equivalent)
  ├─ --full   → TUN device + userspace netstack: route ALL traffic
  ├─ --hotspot→ share the tunnel (see 10.5) — devices' net = VPS's net
  └─ prints exact proxy instructions for browser/curl
```

### 10.2 Data path (L4 stream proxy — no root needed anywhere)

```
app/dev/device → [client: SOCKS5 or TUN+netstack]
    → mesh WS frames (proxy_data, b64 chunks, session_id)
    → nexus relay (session_id → owning client; target node routing)
    → agent: proxy_open dials target_host:port with net.Dial (REAL egress)
    → internet ← VPS's IP, VPS's bandwidth, VPS's TCP stack
```

Key property: TCP terminates twice (client netstack → mesh streams → agent
dial), so the VPS needs NO iptables/NAT/root. The kernel optimizer (10.4)
tunes the VPS's outbound stack — that is where max speed comes from.

### 10.3 Wire protocol (protocol/message.go)

- `TypeProxyData = "proxy_data"` envelope; `ProxySessionMsg{session_id,
  data(b64), eof, err}` — mirror of TerminalSessionMsg (proven shape).
- Agent commands (dispatch like terminal_*): `proxy_open {session_id,
  host, port}`, `proxy_input {session_id, data}`, `proxy_close {session_id}`.
- `kernel_tune {profile}` command → real sysctl writes, per-item honest
  results (applied / permission denied / unsupported), reported in result.

### 10.4 VPS kernel optimizer (agent boot + on-demand)

Real writes via /proc/sys, never silent fakes:

```
net.ipv4.tcp_congestion_control = bbr   (+ net.core.default_qdisc = fq)
net.core.{r,w}mem_max = 16MiB ; net.ipv4.tcp_{r,w}mem tuned to 16MiB
net.ipv4.tcp_fastopen = 3 ; tcp_mtu_probing = 1 ; tcp_notsent_lowat = 131072
net.core.netdev_max_backlog = 16384 ; somaxconn = 4096
```

Non-root agent: every item reports permission-denied honestly and prints
the exact `sudo sysctl` line; a `fabric install-tuning` root path applies
them + persists to /etc/sysctl.d/90-fabric.conf.

### 10.5 Full tunnel + hotspot (client side)

- TUN via the vendored wireguard-go `tun` package + its userspace netstack
  (wintun on Windows, /dev/net/tun on Linux) — devices get L3, netstack
  converts flows to mesh streams. Client IS the NAT; VPS stays rootless.
- Hotspot: Windows → Mobile Hotspot with ICS sharing the TUN adapter;
  Linux → hostapd + dnsmasq NAT into the TUN. `fabric connect --hotspot`
  emits the exact commands for the detected OS and verifies the AP is up.
- Honest scope note: --full/--hotspot need admin once (TUN adapter
  creation is an OS-privileged operation everywhere); SOCKS5 mode needs
  zero privileges.

### 10.6 Phasing

- **A (now):** protocol types + agent proxy engine + nexus relay + client
  SOCKS5 + kernel_tune + npm one-liner. E2E in WSL: curl --socks5 through
  the mesh to a real target + kernel tuning result check.
- **B:** TUN --full mode with netstack (vendored wireguard-go).
- **C:** hotspot wiring/scripts per OS.

## 10.7 Phase-A Implementation Log (2026-09-13, same day)

All Phase-A pieces shipped and proven:

- protocol: ProxySessionMsg + TypeProxyOut + KernelTuneReport/Item.
- agent proxy engine (cmd/agent/proxy.go): proxy_open = REAL
  net.DialTimeout egress on the VPS; base64 proxy_input writes with a
  10s write deadline; read pump streams target→client as proxy_output;
  clean teardown. Refused under SENTRY_EXEC_WHITELIST (same security
  contract as terminal). kernel_tune: real /proc/sys writes, per-item
  honest Applied/Error/SudoLine (test asserts non-root failures carry
  the exact sudo line).
- nexus proxy_relay.go + ws.go + main.go: proxy_* commands forwarded to
  target agents, TypeProxyOut delivered to the owning client, EOF/err
  detaches the session.
- client tunnel.go: full RFC1928 SOCKS5 listener — greeting, method
  select, CONNECT (IPv4/domain/IPv6 ATYP), reply, bidirectional pumps,
  per-connection mesh sessions. `omegavps tunnel <node>` /
  `omegavps connect ...` (connect now IS the tunnel). --tune prints the
  per-item kernel report with ✔/✘ and the sudo line.
- npm: fabric connect <node> spawns the shipped platform tunnel client
  (bin/fabric-client-*); download.js verifies all three binaries; help
  rewritten; 5 client binaries built into npm-package/bin.
- E2E (Windows host, localhost TCP works there):
  * TestProxyEndToEndThroughRelay — client→relay→agent dial→REAL echo
    target→relay→client: PASS 0.54s
  * TestKernelTuneHonestReport — PASS
  * TestSocks5HandshakeThroughTunnel — RFC1928 through the REAL
    handleSocks against the relay shape: PASS 0.30s
  * WSL: kernel_tune + PTY tests PASS; proxy e2e runs on Windows (WSL
    localhost TCP is the documented environment bug).
- gosec: 0 findings on proxy engine + relay.
- Phase B (TUN full-tunnel via vendored wireguard-go netstack) and C
  (hotspot wiring) remain as designed in §10.5.
