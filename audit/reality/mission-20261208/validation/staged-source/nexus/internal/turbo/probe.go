package turbo

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/adaptivetransport"
	"github.com/omega-vps/nexus/internal/fleet"
)

// ProbeConfig limits connect-time RTT sampling so preflight stays cheap.
type ProbeConfig struct {
	// MaxCells is how many alive cells to probe (top by static BW). 0 = 8.
	MaxCells int
	// Timeout per TCP connect. 0 = 300ms.
	Timeout time.Duration
	// ProxyPort is the cell forward-proxy port. 0 = 3128.
	ProxyPort int
}

func (c ProbeConfig) normalized() ProbeConfig {
	if c.MaxCells <= 0 {
		c.MaxCells = 8
	}
	if c.Timeout <= 0 {
		c.Timeout = 300 * time.Millisecond
	}
	if c.ProxyPort <= 0 {
		c.ProxyPort = 3128
	}
	return c
}

// ProbeCellConnectRTT measures TCP connect time to a cell's proxy port.
// This is honest RTT/connect latency — not bulk transfer wall time.
// Returns duration and error (timeout / refused).
func ProbeCellConnectRTT(ctx context.Context, ip string, port int, timeout time.Duration) (time.Duration, error) {
	if ip == "" {
		return 0, fmt.Errorf("empty cell IP")
	}
	if port <= 0 {
		port = 3128
	}
	if timeout <= 0 {
		timeout = 300 * time.Millisecond
	}
	addr := net.JoinHostPort(ip, fmt.Sprintf("%d", port))
	d := net.Dialer{Timeout: timeout}
	start := time.Now()
	conn, err := d.DialContext(ctx, "tcp", addr)
	dur := time.Since(start)
	if err != nil {
		return dur, err
	}
	_ = conn.Close()
	return dur, nil
}

// PreflightDialProbes samples connect RTT for top cells and writes into Adaptive Transport.
// Safe to call with nil Transport (no-op). Concurrent, bounded.
func PreflightDialProbes(ctx context.Context, mgr *fleet.Manager, eng *adaptivetransport.Engine, from string, cfg ProbeConfig) int {
	if mgr == nil || eng == nil {
		return 0
	}
	cfg = cfg.normalized()
	if from == "" {
		from = "core"
	}

	// Collect alive cells with IPs, prefer higher declared BW.
	type hit struct {
		id string
		ip string
		bw float64
	}
	var cells []hit
	for _, n := range mgr.ListNodes() {
		if n == nil || n.IP == "" {
			continue
		}
		if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
			continue
		}
		cells = append(cells, hit{id: n.ID, ip: n.IP, bw: fallbackMbps(n)})
	}
	if len(cells) == 0 {
		return 0
	}
	// Partial sort: pick top MaxCells by bw without full sort import cost.
	for i := 0; i < len(cells); i++ {
		for j := i + 1; j < len(cells); j++ {
			if cells[j].bw > cells[i].bw {
				cells[i], cells[j] = cells[j], cells[i]
			}
		}
	}
	if len(cells) > cfg.MaxCells {
		cells = cells[:cfg.MaxCells]
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	recorded := 0
	for _, c := range cells {
		c := c
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, cfg.Timeout+50*time.Millisecond)
			defer cancel()
			dur, err := ProbeCellConnectRTT(pctx, c.ip, cfg.ProxyPort, cfg.Timeout)
			rttMs := float64(dur.Milliseconds())
			if rttMs < 1 && err == nil {
				rttMs = 1
			}
			ok := err == nil
			loss := 0.0
			if !ok {
				loss = 1.0
			}
			// Connect probe: bandwidth unknown (0). Real bulk BW learned on fetch.
			eng.RecordPath(from, c.id, adaptivetransport.PathProxy, rttMs, 0, loss, 0)
			if ok {
				eng.RecordSuccess(from, c.id, adaptivetransport.PathProxy)
			} else {
				eng.RecordFailure(from, c.id, adaptivetransport.PathProxy)
			}
			mu.Lock()
			recorded++
			mu.Unlock()
		}()
	}
	wg.Wait()
	return recorded
}

// PreflightDialProbes runs connect-time probes for this downloader's Transport.
func (d *Downloader) PreflightDialProbes(ctx context.Context, cfg ProbeConfig) int {
	return PreflightDialProbes(ctx, d.Manager, nil, d.Manager.ListNodes()[0].ID, cfg)
}
