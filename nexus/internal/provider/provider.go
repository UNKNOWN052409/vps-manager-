// Package provider integrates with VPS providers for auto-revival and auto-scaling.
// It implements the "Node" layer in the K8s analogy — providers are the physical
// machines/hypervisors that host VPS "pods".
package provider

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"os"
	"sync"
	"time"
)

// Reviver can reboot/restart a VPS via its provider API.
type Reviver interface {
	// Name returns the provider name (e.g. "digitalocean").
	Name() string
	// Revive attempts to power-cycle the given node ID.
	Revive(ctx context.Context, nodeID string) error
}

// Creator can create new VPS instances via the provider API.
// This enables auto-scaling — the controller can spin up new VPS "pods".
type Creator interface {
	// Name returns the provider name.
	Name() string
	// Create provisions a new VPS with the given name and group tag.
	// Returns the node ID / name of the created VPS.
	Create(ctx context.Context, name, group string) error
}

// ── Backoff Configuration ──

const (
	backoffBase     = 30 * time.Second // first retry after 30s
	backoffMax      = 30 * time.Minute // cap at 30 minutes
	backoffFactor   = 2.0              // exponential multiplier
	backoffJitter   = 0.2              // ±20% jitter
	backoffResetAge = 10 * time.Minute // reset counter if node was stable this long
)

// backoffEntry tracks revive attempts per node.
type backoffEntry struct {
	attempts    int
	lastAttempt time.Time
	// If a subsequent successful heartbeat is seen within backoffResetAge,
	// the counter resets. This prevents a once-failing node from getting
	// throttled forever after it has genuinely recovered.
}

// AutoReviver picks the right provider based on env vars and revives.
// It uses exponential backoff with full jitter between revive attempts
// to avoid hammering provider APIs during mass outages.
type AutoReviver struct {
	providers []Reviver
	creators  []Creator

	mu       sync.Mutex
	backoff  map[string]*backoffEntry // nodeID → backoff state
	reviveIn map[string]time.Time     // nodeID → earliest next revive time
}

func NewAutoReviver() *AutoReviver {
	r := &AutoReviver{
		backoff:  make(map[string]*backoffEntry),
		reviveIn: make(map[string]time.Time),
	}
	if token := os.Getenv("DIGITALOCEAN_TOKEN"); token != "" {
		do := &digitalOcean{token: token}
		r.providers = append(r.providers, do)
		r.creators = append(r.creators, do)
		slog.Info("Provider enabled (revive + create)", "provider", "digitalocean")
	}
	if token := os.Getenv("LINODE_TOKEN"); token != "" {
		ln := &linode{token: token}
		r.providers = append(r.providers, ln)
		r.creators = append(r.creators, ln)
		slog.Info("Provider enabled (revive + create)", "provider", "linode")
	}
	if token := os.Getenv("VULTR_API_KEY"); token != "" {
		vu := &vultrImpl{token: token}
		r.providers = append(r.providers, vu)
		r.creators = append(r.creators, vu)
		slog.Info("Provider enabled (revive + create)", "provider", "vultr")
	}
	return r
}

// Revive attempts to power-cycle a node with exponential backoff.
// Returns ErrBackoff if the node is still in its backoff window.
var ErrBackoff = fmt.Errorf("revive backoff active")

func (a *AutoReviver) Revive(ctx context.Context, nodeID string) error {
	// Check backoff before calling any provider API
	wait, allowed := a.checkBackoff(nodeID)
	if !allowed {
		slog.Warn("Backoff active for node", "node", nodeID, "next_revive_in", wait.Round(time.Second))
		return fmt.Errorf("%w: %s (next attempt in %v)", ErrBackoff, nodeID, wait.Round(time.Second))
	}

	for _, p := range a.providers {
		// Provider API calls have a per-attempt timeout so one slow provider
		// doesn't block the entire revive chain.
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := p.Revive(ctx, nodeID)
		cancel()

		if err == nil {
			a.recordSuccess(nodeID)
			slog.Info("Node revived", "provider", p.Name(), "node", nodeID, "attempt", a.getAttempts(nodeID))
			return nil
		}
		slog.Error("Provider revive failed", "provider", p.Name(), "node", nodeID, "err", err)
	}

	a.recordFailure(nodeID)
	return fmt.Errorf("no provider could revive %s", nodeID)
}

// ResetBackoff clears the backoff state for a node.
// Call this when a node sends a healthy heartbeat — it has genuinely recovered.
func (a *AutoReviver) ResetBackoff(nodeID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.backoff, nodeID)
	delete(a.reviveIn, nodeID)
}

// getAttempts returns the current attempt count (for logging).
func (a *AutoReviver) getAttempts(nodeID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e, ok := a.backoff[nodeID]; ok {
		return e.attempts
	}
	return 0
}

// checkBackoff returns the remaining wait time and whether a revive is allowed.
func (a *AutoReviver) checkBackoff(nodeID string) (time.Duration, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	next, ok := a.reviveIn[nodeID]
	if !ok {
		return 0, true // no backoff recorded
	}

	now := time.Now()
	if now.Before(next) {
		return next.Sub(now), false // still in backoff window
	}

	// Backoff window expired — allow but don't delete entry yet
	return 0, true
}

// recordFailure increments backoff state after a failed revive.
func (a *AutoReviver) recordFailure(nodeID string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	entry, ok := a.backoff[nodeID]
	if !ok {
		entry = &backoffEntry{}
		a.backoff[nodeID] = entry
	}

	entry.attempts++
	entry.lastAttempt = time.Now()

	// Full-jitter exponential backoff:
	//   wait = random(0, min(max, base * 2^attempts))
	base := float64(backoffBase) * math.Pow(backoffFactor, float64(entry.attempts-1))
	cap := float64(backoffMax)
	window := math.Min(cap, base)
	wait := time.Duration(rand.Int63n(int64(window)))

	a.reviveIn[nodeID] = time.Now().Add(wait)

	slog.Warn("Backoff set", "node", nodeID, "attempt", entry.attempts, "wait", wait.Round(time.Second), "cap", backoffMax.Round(time.Second))
}

// recordSuccess clears backoff after a successful revive.
func (a *AutoReviver) recordSuccess(nodeID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.backoff, nodeID)
	delete(a.reviveIn, nodeID)
}

// Create provisions a new VPS with the given name and group tag.
func (a *AutoReviver) Create(ctx context.Context, name, group string) error {
	for _, c := range a.creators {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := c.Create(ctx, name, group)
		cancel()
		if err == nil {
			slog.Info("VPS created", "provider", c.Name(), "name", name, "group", group)
			return nil
		}
		slog.Error("VPS create failed", "provider", c.Name(), "name", name, "err", err)
	}
	return fmt.Errorf("no provider could create %s", name)
}

// HasProvider returns true if at least one reviver is configured.
func (a *AutoReviver) HasProvider() bool {
	return len(a.providers) > 0
}

// CanCreate returns true if at least one creator is configured.
func (a *AutoReviver) CanCreate() bool {
	return len(a.creators) > 0
}

// envOrDefault returns the env var value or a default.
func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
