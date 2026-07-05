// Package provider integrates with VPS providers for auto-revival and auto-scaling.
// It implements the "Node" layer in the K8s analogy — providers are the physical
// machines/hypervisors that host VPS "pods".
package provider

import (
	"context"
	"fmt"
	"log"
	"os"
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

// AutoReviver picks the right provider based on env vars and revives.
type AutoReviver struct {
	providers []Reviver
	creators  []Creator
}

func NewAutoReviver() *AutoReviver {
	r := &AutoReviver{}
	if token := os.Getenv("DIGITALOCEAN_TOKEN"); token != "" {
		do := &digitalOcean{token: token}
		r.providers = append(r.providers, do)
		r.creators = append(r.creators, do)
		log.Println("[Provider] DigitalOcean enabled (revive + create)")
	}
	if token := os.Getenv("LINODE_TOKEN"); token != "" {
		ln := &linode{token: token}
		r.providers = append(r.providers, ln)
		r.creators = append(r.creators, ln)
		log.Println("[Provider] Linode enabled (revive + create)")
	}
	if token := os.Getenv("VULTR_API_KEY"); token != "" {
		vu := &vultrImpl{token: token}
		r.providers = append(r.providers, vu)
		r.creators = append(r.creators, vu)
		log.Println("[Provider] Vultr enabled (revive + create)")
	}
	return r
}

func (a *AutoReviver) Revive(ctx context.Context, nodeID string) error {
	for _, p := range a.providers {
		err := p.Revive(ctx, nodeID)
		if err == nil {
			log.Printf("[Provider] %s revived %s", p.Name(), nodeID)
			return nil
		}
		log.Printf("[Provider] %s failed for %s: %v", p.Name(), nodeID, err)
	}
	return fmt.Errorf("no provider could revive %s", nodeID)
}

func (a *AutoReviver) Create(ctx context.Context, name, group string) error {
	for _, c := range a.creators {
		err := c.Create(ctx, name, group)
		if err == nil {
			log.Printf("[Provider] %s created VPS %s (group=%s)", c.Name(), name, group)
			return nil
		}
		log.Printf("[Provider] %s create failed for %s: %v", c.Name(), name, err)
	}
	return fmt.Errorf("no provider could create %s", name)
}

func (a *AutoReviver) HasProvider() bool {
	return len(a.providers) > 0
}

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
