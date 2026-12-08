package capability

import (
	"fmt"
	"math"
	"time"

	"github.com/omega-vps/protocol"
)

// ObservationMaxAge and ObservationFutureSkew apply to original collection times.
const (
	ObservationMaxAge               = 2 * time.Minute
	ObservationFutureSkew           = 5 * time.Second
	CapacitySourceVisibleBestEffort = "visible_best_effort"
)

// ObservationFresh never substitutes receipt time for absent collection evidence.
func ObservationFresh(at, now time.Time) bool {
	return !at.IsZero() && at.UnixMilli() > 0 &&
		!at.Before(now.Add(-ObservationMaxAge)) && !at.After(now.Add(ObservationFutureSkew))
}

// SetCapacityEnvelope replaces the owned typed observation and withdraws previous
// CPU/RAM values. A present but unusable envelope must not fall back to legacy
// positive fields. Bounds describe visible best effort, never reserved capacity.
func (cs *CapabilitySet) SetCapacityEnvelope(envelope *protocol.CapacityEnvelope) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.capacity = protocol.CloneCapacityEnvelope(envelope)
	delete(cs.Caps, CapCPUCores)
	delete(cs.Caps, CapRAMGB)
	if cs.capacity == nil {
		return
	}
	observedAt := time.UnixMilli(cs.capacity.AtUnixMS)
	cs.LastScan = observedAt
	if !ObservationFresh(observedAt, time.Now()) {
		return
	}
	if cs.Caps == nil {
		cs.Caps = make(map[string]Capability)
	}
	if value, ok := cs.capacity.BestEffortCPU(); ok {
		cs.Caps[CapCPUCores] = Capability{
			Type: TypeCompute, Name: CapCPUCores, Value: float64(value) / 1000,
			Unit: "cores", Source: CapacitySourceVisibleBestEffort, Updated: observedAt,
		}
	}
	if value, ok := cs.capacity.BestEffortMemory(); ok {
		cs.Caps[CapRAMGB] = Capability{
			Type: TypeMemory, Name: CapRAMGB, Value: float64(value) / (1 << 30),
			Unit: "GiB", Source: CapacitySourceVisibleBestEffort, Updated: observedAt,
		}
	}
}

// CapacityEnvelope returns an independent copy, retaining original uncertainty.
func (cs *CapabilitySet) CapacityEnvelope() *protocol.CapacityEnvelope {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return protocol.CloneCapacityEnvelope(cs.capacity)
}

// Clone returns an owned graph/snapshot copy without copying a mutex.
func (cs *CapabilitySet) Clone() *CapabilitySet {
	if cs == nil {
		return nil
	}
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	out := NewCapabilitySet(cs.NodeID)
	out.LastScan = cs.LastScan
	for name, value := range cs.Caps {
		out.Caps[name] = value
	}
	out.capacity = protocol.CloneCapacityEnvelope(cs.capacity)
	return out
}

func finiteNonnegative(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

// CheckResourceRequirements is a hard pre-ranking ceiling/headroom check. Zero
// requirements impose no demand. Positive requirements need fresh typed evidence;
// a known zero remains known, but cannot satisfy positive demand. Sampled memory
// headroom is not a reservation; callers must separately account for commitments.
func CheckResourceRequirements(envelope *protocol.CapacityEnvelope, minCPUCores, minRAMGiB float64, now time.Time) error {
	if !finiteNonnegative(minCPUCores) || !finiteNonnegative(minRAMGiB) {
		return fmt.Errorf("invalid CPU/RAM requirements")
	}
	if minCPUCores == 0 && minRAMGiB == 0 {
		return nil
	}
	if envelope == nil || !ObservationFresh(time.UnixMilli(envelope.AtUnixMS), now) {
		return fmt.Errorf("CPU/RAM capacity observation missing or expired")
	}
	if minCPUCores > 0 {
		value, ok := envelope.BestEffortCPU()
		if !ok || float64(value)/1000 < minCPUCores {
			return fmt.Errorf("CPU capacity unknown or below positive minimum")
		}
	}
	if minRAMGiB > 0 {
		value, ok := envelope.BestEffortMemoryAvailable()
		if !ok || float64(value)/(1<<30) < minRAMGiB {
			return fmt.Errorf("memory headroom unknown or below positive minimum")
		}
	}
	return nil
}
