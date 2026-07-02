# Project OmegaVPS: Distributed Self-Healing Orchestrator

## 1. Product Vision
A lightweight, distributed system to keep a fleet of low-end VPS nodes alive, healthy, and optimized. It distinguishes between intentional user shutdowns and system crashes, providing a single Telegram-based control plane for thousands of nodes.

## 2. Architecture

### A. The Sentry (Agent - Rust)
The Sentry is a tiny binary installed on every VPS.
- **Memory Target:** < 10MB RSS.
- **Footprint:** Static binary (no dependencies).
- **Core Modules:**
    - `Heartbeat`: Sends a binary pulse to the Nexus every 15s.
    - `DeathWatch`: Hooks into system signals. If `SIGTERM`/`SIGINT` is detected, it sends a `USER_INTENT_SHUTDOWN` packet before exiting.
    - `HealthCheck`: Monitors CPU/RAM/Disk. Triggers `Auto-Compact` when thresholds are hit.
    - `Optimizer`: 
        - Memory: Flushes page cache, manages zRAM.
        - Storage: Cleans `/tmp`, rotates logs, removes orphaned packages.
    - `Executor`: Receives commands from Nexus (e.g., `restart_service`, `update_config`).

### B. The Nexus (Master - Go)
The central brain managing the fleet.
- **State Engine:** SQLite (for persistence) + In-memory map (for real-time heartbeat tracking).
- **Node Registry:** Maps NodeID $\rightarrow$ Status (Alive, Crashed, User-Shutdown, Overloaded).
- **Traffic Manager:** Logic to distribute load or notify the user when a specific node is hitting its limit.
- **Telegram Bridge:** 
    - `/status`: List all nodes and health scores.
    - `/revive <id>`: Attempt to wake/restart a node (via provider API if available).
    - `/optimize all`: Trigger auto-compact across the whole fleet.
    - `/shutdown <id>`: Graceful remote shutdown.

### C. The Protocol (Protobuf)
Binary packets to minimize bandwidth:
- `Pulse`: `{ node_id, cpu_load, ram_used, disk_free, timestamp }`
- `Event`: `{ node_id, event_type: [CRASH, USER_SHUTDOWN, REBOOT], timestamp }`
- `Command`: `{ cmd_id, action: [OPTIMIZE, RESTART, SHUTDOWN], params }`

## 3. The "Self-Healing" Logic
1. **Normal State:** Node sends `Pulse` $\rightarrow$ Nexus updates "Last Seen".
2. **Intentional Shutdown:** Node detects shutdown $\rightarrow$ Sends `USER_INTENT_SHUTDOWN` $\rightarrow$ Nexus marks node as "Off (User)".
3. **Crash State:** Nexus misses 3 consecutive `Pulse` packets $\rightarrow$ Nexus checks if `USER_INTENT_SHUTDOWN` was received $\rightarrow$ If NO, marks node as "CRASHED" $\rightarrow$ Sends alert to Telegram.
4. **Recovery:** Node comes back online $\rightarrow$ Sends `Pulse` $\rightarrow$ Nexus marks as "Recovered" and logs the downtime duration for analysis.

## 4. Roadmap
- [ ] **Phase 1: The Protocol.** Define `.proto` files for binary communication.
- [ ] **Phase 2: The Sentry (MVP).** Rust agent with heartbeat and basic health monitoring.
- [ ] **Phase 3: The Nexus (MVP).** Go server to track heartbeats and basic SQLite storage.
- [ ] **Phase 4: Telegram Integration.** Command-and-control bot.
- [ ] **Phase 5: Optimization Suite.** Implement `Auto-Compact` and Low-End tuning.
- [ ] **Phase 6: Windows/RDP Agent.** Port Sentry to Windows Service.
- [ ] **Phase 7: Stress Test.** Deploy to 10+ nodes $\rightarrow$ Scale to 100 $\rightarrow$ Scale to 1000.
