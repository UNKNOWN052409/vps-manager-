package adapter

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

// TestPropertyRegistryFirstRegistrationWins checks generated insertion histories
// against a model retaining the first object for each type. Real adapter
// constructors are used; no lifecycle methods or external engines are invoked.
func TestPropertyRegistryFirstRegistrationWins(t *testing.T) {
	constructors := []func(*deca.Executor) RuntimeAdapter{
		NewSSHAdapter, NewWSAgentAdapter, NewLightningAdapter, NewColabAdapter,
		NewRenderAdapter, NewCustomAdapter, NewAPIAdapter, NewDockerAdapter,
		NewSandboxAdapter, NewTunnelAdapter, NewVPSBridgeAdapter,
	}
	for _, seed := range []int64{1, 7, 42, 20261207} {
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			step := -1
			defer func() {
				if value := recover(); value != nil {
					t.Fatalf("seed=%d step=%d: registration history panicked: %v", seed, step, value)
				}
			}()
			rng := rand.New(rand.NewSource(seed))
			order := rng.Perm(len(constructors))
			registry := NewRegistry()
			first := make(map[protocol.WorkloadType]RuntimeAdapter)
			for step = 0; step < 512; step++ {
				pick := rng.Intn(len(constructors))
				if step < 2*len(order) {
					pick = order[step/2] // guarantee fresh/duplicate pairs for every type
				}
				candidate := constructors[pick](nil)
				typ := candidate.Type()
				_, duplicate := first[typ]
				err := registry.Register(candidate)
				if duplicate {
					if err == nil {
						t.Fatalf("seed=%d step=%d type=%q: duplicate was accepted", seed, step, typ)
					}
				} else {
					if err != nil {
						t.Fatalf("seed=%d step=%d type=%q: first registration failed: %v", seed, step, typ, err)
					}
					first[typ] = candidate
				}

				listed := registry.List()
				if len(listed) != len(first) {
					t.Fatalf("seed=%d step=%d: List has %d objects, want %d", seed, step, len(listed), len(first))
				}
				seen := make(map[protocol.WorkloadType]bool)
				for _, object := range listed {
					if object == nil || seen[object.Type()] || first[object.Type()] != object {
						t.Fatalf("seed=%d step=%d: List lost, duplicated, or replaced an original object", seed, step)
					}
					seen[object.Type()] = true
				}
				if len(listed) > 0 {
					listed[0] = nil // the returned slice must not mutate the registry
				}
				for key, original := range first {
					got, err := registry.Get(key)
					if err != nil || got != original {
						t.Fatalf("seed=%d step=%d type=%q: first object replaced or missing (err=%v)", seed, step, key, err)
					}
				}
				unknown := protocol.WorkloadType(fmt.Sprintf("unknown.%d.%d", seed, step))
				if got, err := registry.Get(unknown); err == nil || got != nil {
					t.Fatalf("seed=%d step=%d: unknown lookup returned %v, err=%v", seed, step, got, err)
				}
			}
		})
	}
}
