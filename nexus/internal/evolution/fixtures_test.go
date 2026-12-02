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
	k *fabrickernel.Kernel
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

// seedTwin returns a real *digitaltwin.Twin pre-seeded with healthy capacity.
// The twin implements TwinSimulator directly — no wrapper, no override.
func seedTwin() *digitaltwin.Twin {
	t := digitaltwin.NewTwin()
	t.SimulateChange("placement", map[string]interface{}{
		"workload_id": "wl-seed",
		"node_id":     "node-1",
		"cpu_req":     2.0,
		"ram_req":     2048,
		"cpu_cores":   16,
		"ram_mb":      64000,
		"disk_mb":     1000000,
	})
	t.SimulateChange("placement", map[string]interface{}{
		"workload_id": "wl-seed-2",
		"node_id":     "node-2",
		"cpu_req":     2.0,
		"ram_req":     2048,
		"cpu_cores":   32,
		"ram_mb":      128000,
		"disk_mb":     2000000,
	})
	return t
}
