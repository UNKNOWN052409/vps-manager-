// Heartbeat loop for the modular fabric-agent: samples REAL system metrics
// via gopsutil and pushes protocol.Heartbeat envelopes over the transport
// connection every interval. This is what makes the agent a live mesh
// member instead of a connected-but-idle socket.
package bootstrap

import (
	"context"
	"log/slog"
	"time"

	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
	"github.com/omega-vps/sentry/internal/transport"
)

// startHeartbeatLoop samples real metrics and sends heartbeats until the
// context ends. It never returns an error — a heartbeat failure logs and
// retries next tick; the supervised reconnect below owns recovery.
func startHeartbeatLoop(ctx context.Context, mgr transport.Manager, nodeID, group string, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	go func() {
		collector := platform.NewCollector()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		// First heartbeat goes out immediately so nexus sees the node at
		// once instead of after a full interval.
		sendHeartbeat(ctx, mgr, nodeID, group, collector)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sendHeartbeat(ctx, mgr, nodeID, group, collector)
			}
		}
	}()
}

// StartReconnectSupervisor watches the connection forever: whenever it
// drops below StateConnected, Reconnect() runs with capped backoff until
// the core is reachable again (a dead socket must self-heal; the single
// Reconnect() call's 3-attempt budget was never enough for a long-lived
// agent).
func StartReconnectSupervisor(ctx context.Context, mgr transport.Manager) {
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		delay := time.Second
		const maxDelay = 30 * time.Second
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if mgr.State() == transport.StateConnected {
					delay = time.Second // reset backoff while healthy
					continue
				}
				slog.Warn("[Bootstrap] transport down, reconnecting", "backoff", delay)
				rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				_ = mgr.Reconnect(rctx)
				cancel()
				time.Sleep(delay)
				delay *= 2
				if delay > maxDelay {
					delay = maxDelay
				}
			}
		}
	}()
}

type heartbeatSampler interface {
	Sample() *platform.Stats
}

func sendHeartbeat(ctx context.Context, mgr transport.Manager, nodeID, group string, collector heartbeatSampler) {
	conn := mgr.Connection()
	if conn == nil || ctx.Err() != nil {
		return
	}
	stats := collector.Sample()
	hb := protocol.Heartbeat{
		NodeID: nodeID, NodeGroup: group,
		Platform: stats.Platform, Arch: stats.Arch, Distro: stats.Distro,
		CPU: stats.CPUPercent, RAM: stats.RAMUsedMB, RAMTotal: stats.RAMTotalMB,
		Disk: stats.DiskFreeMB, DiskTotal: stats.DiskTotalMB,
		NetSent: stats.NetSent, NetRecv: stats.NetRecv,
		Uptime: stats.Uptime, Load1: stats.Load1, Load5: stats.Load5,
		Sample: protocol.CloneHeartbeatSample(stats.Sample),
	}
	env := protocol.MarshalHeartbeat(hb)
	data := protocol.MarshalEnv(env)
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := conn.Send(sendCtx, data); err != nil {
		slog.Warn("[Bootstrap] heartbeat send failed", "error", err)
	}
}
