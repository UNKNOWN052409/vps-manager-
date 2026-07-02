// Package provider integrates with VPS providers for auto-revival.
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

// AutoReviver picks the right provider based on env vars and revives.
type AutoReviver struct {
	providers []Reviver
}

func NewAutoReviver() *AutoReviver {
	r := &AutoReviver{}
	if token := os.Getenv("DIGITALOCEAN_TOKEN"); token != "" {
		r.providers = append(r.providers, &digitalOcean{token: token})
		log.Println("[Provider] DigitalOcean enabled")
	}
	if token := os.Getenv("LINODE_TOKEN"); token != "" {
		r.providers = append(r.providers, &linode{token: token})
		log.Println("[Provider] Linode enabled")
	}
	if token := os.Getenv("VULTR_API_KEY"); token != "" {
		r.providers = append(r.providers, &vultrImpl{token: token})
		log.Println("[Provider] Vultr enabled")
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

func (a *AutoReviver) HasProvider() bool {
	return len(a.providers) > 0
}
