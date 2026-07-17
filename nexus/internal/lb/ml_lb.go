package lb

import (
	"log/slog"
	"math"

	"github.com/omega-vps/nexus/internal/mlbridge"
)


// SetBanditClient attaches a contextual bandit client to the load balancer.
// When set, the bandit augments backend selection with ML-based routing.
// The bandit is called per-request with a 500ms timeout; if it fails or
// times out, the heuristic Score() is used as fallback.
func (b *Balancer) SetBanditClient(client *mlbridge.BanditClient) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bandit = client
}

// BestBackendWithBandit returns the healthiest backend, using the bandit
// to refine the selection when multiple backends are close in score.
func (b *Balancer) BestBackendWithBandit(service string) *Backend {
	b.mu.RLock()
	bandit := b.bandit
	b.mu.RUnlock()

	if bandit == nil {
		return b.BestBackend(service)
	}

	// Get top candidates first
	candidates := b.topCandidates(service, 3)
	if len(candidates) == 0 {
		return nil
	}
	if len(candidates) == 1 {
		return candidates[0]
	}

	// Build context vector for the bandit
	// Use the first candidate's metrics as the current context
	ctx := candidates[0]
	contextVec := []float64{
		0,                                    // backend_id (will be selected by bandit)
		ctx.CPUUsage,                         // cpu_percent
		ctx.RAMUsagePercent,                  // ram_percent
		float64(ctx.ActiveConns),             // active_connections
		ctx.Load1,                            // load1 as latency proxy
		0,                                    // recent_failures
		0,                                    // request_rate
		0,                                    // hour_of_day
		0,                                    // request_size_kb
		0.5,                                  // path_complexity
		1.0,                                  // backend_health_score
		0,                                    // last_latency_ms
		float64(ctx.ActiveConns),             // concurrent_requests
		0,                                    // disk_iowait
		0,                                    // network_rtt_ms
		1.0,                                  // cache_hit_rate
	}

	action, err := bandit.SelectAction(contextVec)
	if err != nil {
		slog.Warn("[LB] Bandit call failed, using heuristic", "err", err)
		return b.BestBackend(service)
	}

	// action.Action is 0-9, use it to select from candidates
	idx := action.Action % len(candidates)
	selected := candidates[idx]
	slog.Debug("[LB] Bandit selected", "backend", selected.Address, "action", action.Action, "from", len(candidates))
	return selected
}

// topCandidates returns up to n backends with the lowest scores for a service.
func (b *Balancer) topCandidates(service string, n int) []*Backend {
	b.mu.RLock()
	defer b.mu.RUnlock()

	type scored struct {
		be    *Backend
		score float64
	}
	var all []scored
	for _, be := range b.backends {
		if be.Service != service {
			continue
		}
		score := be.Score()
		if score >= math.MaxFloat64 {
			continue
		}
		all = append(all, scored{be, score})
	}
	if len(all) == 0 {
		return nil
	}
	// Sort by score ascending
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			if all[j].score < all[i].score {
				all[i], all[j] = all[j], all[i]
			}
		}
	}
	if len(all) > n {
		all = all[:n]
	}
	out := make([]*Backend, len(all))
	for i, s := range all {
		out[i] = s.be
	}
	return out
}
