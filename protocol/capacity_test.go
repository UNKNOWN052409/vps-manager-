package protocol

import (
	"encoding/json"
	"math"
	"testing"
)

func capacityTestEnvelope(state CapacityState, value *int64, reasons ...CapacityUncertainty) *CapacityEnvelope {
	return &CapacityEnvelope{
		AtUnixMS:      1700000000000,
		Scope:         CapacityScopeVisible,
		CPUMillicores: CapacityBound{State: state, UpperBound: value, Sources: []string{"affinity", "cpu.max"}, Uncertainty: reasons},
	}
}

func TestCapacityEvidenceAndZero(t *testing.T) {
	zero, quota, negative := int64(0), int64(2000), int64(-1)
	for _, tt := range []struct {
		name     string
		envelope *CapacityEnvelope
		value    int64
		known    bool
	}{
		{"absent", nil, 0, false},
		{"unknown", capacityTestEnvelope(CapacityUnknown, nil), 0, false},
		{"unknown numeric observation", capacityTestEnvelope(CapacityUnknown, &quota), 0, false},
		{"measured zero", capacityTestEnvelope(CapacityMeasured, &zero), 0, true},
		{"visible hidden zero", capacityTestEnvelope(CapacityUnknown, &zero, CapacityHiddenAncestors), 0, true},
		{"visible quota", capacityTestEnvelope(CapacityUnknown, &quota, CapacityHiddenAncestors), 2000, true},
		{"partial visible quota", capacityTestEnvelope(CapacityUnknown, &quota, CapacityHiddenAncestors, CapacityIncompleteSample), 0, false},
		{"migration", capacityTestEnvelope(CapacityUnknown, &quota, CapacityHierarchyChanged), 0, false},
		{"unsupported", capacityTestEnvelope(CapacityUnknown, &quota, CapacityUnsupported), 0, false},
		{"future reason", capacityTestEnvelope(CapacityUnknown, &quota, CapacityUncertainty("future")), 0, false},
		{"contradictory evidence", capacityTestEnvelope(CapacityMeasured, &quota, CapacityHiddenAncestors), 0, false},
		{"unlimited is not numeric capacity", capacityTestEnvelope(CapacityState("unlimited"), &quota), 0, false},
		{"negative", capacityTestEnvelope(CapacityMeasured, &negative), 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			value, known := tt.envelope.BestEffortCPU()
			if value != tt.value || known != tt.known {
				t.Fatalf("got (%d,%v), want (%d,%v)", value, known, tt.value, tt.known)
			}
		})
	}
}

func TestCapacityProvenanceRequired(t *testing.T) {
	value := int64(2000)
	for _, mutate := range []func(*CapacityEnvelope){
		func(c *CapacityEnvelope) { c.AtUnixMS = 0 },
		func(c *CapacityEnvelope) { c.AtUnixMS = -1 },
		func(c *CapacityEnvelope) { c.Scope = "host_guarantee" },
		func(c *CapacityEnvelope) { c.CPUMillicores.Sources = nil },
		func(c *CapacityEnvelope) { c.CPUMillicores.Sources = []string{""} },
	} {
		c := capacityTestEnvelope(CapacityMeasured, &value)
		mutate(c)
		if _, ok := c.BestEffortCPU(); ok {
			t.Fatalf("missing provenance admitted: %+v", c)
		}
	}
}

func TestCapacityMemoryAndSnapshot(t *testing.T) {
	cpu, total, available := int64(1500), int64(16<<30), int64(17<<30)
	c := capacityTestEnvelope(CapacityMeasured, &cpu)
	c.MemoryTotalBytes = CapacityBound{State: CapacityUnknown, UpperBound: &total, Sources: []string{"memory.max", "host total"}, Uncertainty: []CapacityUncertainty{CapacityHiddenAncestors}}
	c.MemoryAvailableBytes = CapacityBound{State: CapacityUnknown, UpperBound: &available, Sources: []string{"memory.current"}, Uncertainty: []CapacityUncertainty{CapacityHiddenAncestors}}
	c.Limitations = []string{"shared visible ceiling"}
	if got, ok := c.BestEffortMemoryAvailable(); !ok || got != total {
		t.Fatalf("headroom not clamped to total: %d %v", got, ok)
	}
	copy := CloneCapacityEnvelope(c)
	*copy.CPUMillicores.UpperBound = 0
	*copy.MemoryTotalBytes.UpperBound = 0
	*copy.MemoryAvailableBytes.UpperBound = 0
	copy.MemoryTotalBytes.Uncertainty[0] = CapacityIncompleteSample
	copy.CPUMillicores.Sources[0] = "mutated"
	copy.Limitations[0] = "mutated"
	if got, ok := c.BestEffortCPU(); !ok || got != 1500 || c.CPUMillicores.Sources[0] != "affinity" {
		t.Fatal("clone changed CPU evidence")
	}
	if got, ok := c.BestEffortMemory(); !ok || got != 16<<30 || *c.MemoryAvailableBytes.UpperBound != 17<<30 || c.Limitations[0] != "shared visible ceiling" {
		t.Fatal("clone changed memory evidence")
	}
	c.MemoryAvailableBytes.Uncertainty = append(c.MemoryAvailableBytes.Uncertainty, CapacityIncompleteSample)
	if _, ok := c.BestEffortMemoryAvailable(); ok {
		t.Fatal("partial usage read became memory headroom")
	}
}

func TestCapacityIntegerWireBoundaries(t *testing.T) {
	for _, value := range []int64{0, 1, 999, 1000, 2000, 1<<53 + 1, math.MaxInt64} {
		c := capacityTestEnvelope(CapacityMeasured, &value)
		wire, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		var decoded CapacityEnvelope
		if err := json.Unmarshal(wire, &decoded); err != nil {
			t.Fatal(err)
		}
		if got, ok := decoded.BestEffortCPU(); !ok || got != value {
			t.Fatalf("integer precision lost: got %d, want %d", got, value)
		}
	}
	for _, wire := range []string{
		`{"cpu_millicores":{"upper_bound":0.5}}`,
		`{"cpu_millicores":{"upper_bound":9223372036854775808}}`,
		`{"cpu_millicores":{"upper_bound":1e999}}`,
	} {
		var decoded CapacityEnvelope
		if err := json.Unmarshal([]byte(wire), &decoded); err == nil {
			t.Fatalf("non-integer/overflow wire accepted: %s", wire)
		}
	}
	var absent CapacityEnvelope
	if err := json.Unmarshal([]byte(`{}`), &absent); err != nil {
		t.Fatal(err)
	}
	if _, known := absent.BestEffortCPU(); known {
		t.Fatal("absent wire became measured zero")
	}
}
