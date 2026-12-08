package protocol

// CapacityState describes measurement evidence, never ownership or a reservation.
type CapacityState string

const (
	CapacityMeasured CapacityState = "measured"
	CapacityUnknown  CapacityState = "unknown"
)

type CapacityScope string

// CapacityScopeVisible covers sampled process affinity and visible cgroup mounts.
// A namespace can hide additional constraints even when its mount root is /.
const CapacityScopeVisible CapacityScope = "visible"

type CapacityUncertainty string

const (
	CapacityHiddenAncestors  CapacityUncertainty = "hidden_ancestors"
	CapacityIncompleteSample CapacityUncertainty = "incomplete_sample"
	CapacityHierarchyChanged CapacityUncertainty = "hierarchy_changed"
	CapacityUnsupported      CapacityUncertainty = "unsupported"
)

// CapacityBound retains an observed upper bound even when effective capacity is
// unknown. Nil differs from a measured zero. Hidden ancestors may impose a lower
// ceiling; no field establishes dedicated cores, free memory, or a guaranteed fit.
type CapacityBound struct {
	State       CapacityState         `json:"state"`
	UpperBound  *int64                `json:"upper_bound"`
	Sources     []string              `json:"sources"`
	Uncertainty []CapacityUncertainty `json:"uncertainty,omitempty"`
}

// CapacityEnvelope uses integer millicores and bytes, independently of legacy
// whole cores and GiB fields. AtUnixMS is collection time, not heartbeat receipt
// time. Consumers must check sample age and account for their own commitments.
type CapacityEnvelope struct {
	AtUnixMS             int64         `json:"at_unix_ms"`
	Scope                CapacityScope `json:"scope"`
	CPUMillicores        CapacityBound `json:"cpu_millicores"`
	MemoryTotalBytes     CapacityBound `json:"memory_total_bytes"`
	MemoryAvailableBytes CapacityBound `json:"memory_available_bytes"`
	Limitations          []string      `json:"limitations,omitempty"`
}

func (c *CapacityEnvelope) bestEffort(bound CapacityBound) (int64, bool) {
	if c == nil || c.AtUnixMS <= 0 || c.Scope != CapacityScopeVisible || bound.UpperBound == nil || *bound.UpperBound < 0 {
		return 0, false
	}
	if len(bound.Sources) == 0 {
		return 0, false
	}
	for _, source := range bound.Sources {
		if source == "" {
			return 0, false
		}
	}
	switch bound.State {
	case CapacityMeasured:
		if len(bound.Uncertainty) != 0 {
			return 0, false
		}
	case CapacityUnknown:
		if len(bound.Uncertainty) == 0 {
			return 0, false
		}
		for _, reason := range bound.Uncertainty {
			if reason != CapacityHiddenAncestors {
				return 0, false
			}
		}
	default:
		return 0, false
	}
	return *bound.UpperBound, true
}

// BestEffortCPU returns a visible upper bound, including a known zero. A true
// result permits a bounded best-effort policy; it does not establish entitlement,
// exclusive ownership, freshness, or successful admission for a workload.
func (c *CapacityEnvelope) BestEffortCPU() (int64, bool) {
	if c == nil {
		return 0, false
	}
	return c.bestEffort(c.CPUMillicores)
}

// BestEffortMemory returns the visible total ceiling, not current headroom.
func (c *CapacityEnvelope) BestEffortMemory() (int64, bool) {
	if c == nil {
		return 0, false
	}
	return c.bestEffort(c.MemoryTotalBytes)
}

// BestEffortMemoryAvailable returns sampled headroom clamped to the total
// ceiling. Subtract commitments not already charged in sampled usage separately.
func (c *CapacityEnvelope) BestEffortMemoryAvailable() (int64, bool) {
	if c == nil {
		return 0, false
	}
	available, ok := c.bestEffort(c.MemoryAvailableBytes)
	total, totalOK := c.BestEffortMemory()
	if !ok || !totalOK {
		return 0, false
	}
	if available > total {
		available = total
	}
	return available, true
}

// CloneCapacityEnvelope returns an independent snapshot. Callers must own the
// source while copying; subsequent pointer/slice mutation cannot alter the copy.
func CloneCapacityEnvelope(c *CapacityEnvelope) *CapacityEnvelope {
	if c == nil {
		return nil
	}
	out := *c
	out.CPUMillicores = cloneCapacityBound(c.CPUMillicores)
	out.MemoryTotalBytes = cloneCapacityBound(c.MemoryTotalBytes)
	out.MemoryAvailableBytes = cloneCapacityBound(c.MemoryAvailableBytes)
	out.Limitations = append([]string(nil), c.Limitations...)
	return &out
}

func cloneCapacityBound(b CapacityBound) CapacityBound {
	if b.UpperBound != nil {
		value := *b.UpperBound
		b.UpperBound = &value
	}
	b.Sources = append([]string(nil), b.Sources...)
	b.Uncertainty = append([]CapacityUncertainty(nil), b.Uncertainty...)
	return b
}
