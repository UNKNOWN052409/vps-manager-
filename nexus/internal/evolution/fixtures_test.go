package evolution

import (
	"sync"

	"github.com/omega-vps/nexus/internal/digitaltwin"
	"github.com/omega-vps/nexus/internal/fabrickernel"
)

// ── Real kernel wrapper for tests ──
// kernelBridge wraps a real *fabrickernel.Kernel with a publish counter.
// It is NOT a mock — it calls the real Kernel.Publish() for every event.
// The counter is test-only observability (real kernel has no queryable counter).

type kernelBridge struct {
	k  *fabrickernel.Kernel
	mu sync.Mutex
	n  int
}

func newKernelBridge() *kernelBridge {
	return &kernelBridge{k: fabrickernel.New("evo-test")}
}

func (b *kernelBridge) PublishEvent(eventType, source string, data map[string]interface{}) {
	b.mu.Lock()
	b.n++
	b.mu.Unlock()
	b.k.Publish(fabrickernel.Event{
		Type:   eventType,
		Source: source,
		Data:   data,
		Pillar: fabrickernel.PillarEvolution,
	})
}

func (b *kernelBridge) eventsPublished() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.n
}

// seedTwin returns a real *digitaltwin.Twin synced with healthy fleet state.
// The twin implements TwinSimulator directly — no wrapper, no override.
func seedTwin() *digitaltwin.Twin {
	t := digitaltwin.NewTwin()
	t.UpdateNodeFromReal(digitaltwin.TwinNode{
		ID:       "node-1",
		CPUCores: 16,
		RAMMB:    64000,
		DiskMB:   1000000,
		CPULoad:  2.0 / 16,
		RAMUsed:  2048.0 / 64000,
	})
	t.UpdateNodeFromReal(digitaltwin.TwinNode{
		ID:       "node-2",
		CPUCores: 32,
		RAMMB:    128000,
		DiskMB:   2000000,
		CPULoad:  2.0 / 32,
		RAMUsed:  2048.0 / 128000,
	})
	return t
}
