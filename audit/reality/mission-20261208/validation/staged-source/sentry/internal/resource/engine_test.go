package resource

import (
	"context"
	"encoding/json"
	"math"
	"runtime"
	"testing"
	"time"
)

func TestResourceInventory_Discover(t *testing.T) {
	ri := NewResourceInventory()
	inv, err := ri.Discover(context.Background())
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	if inv == nil {
		t.Fatal("Discover returned no inventory")
	}
	if inv.ObservedCPUCount <= 0 || inv.ObservedCPUCount != runtime.NumCPU() {
		t.Errorf("observed CPU count = %d, want runtime.NumCPU() = %d", inv.ObservedCPUCount, runtime.NumCPU())
	}
	if inv.ObservedMemTotalBytes < 0 || inv.ObservedMemAvailBytes < 0 || (inv.ObservedMemTotalBytes > 0 && inv.ObservedMemAvailBytes > inv.ObservedMemTotalBytes) {
		t.Errorf("invalid host memory observations: total=%d available=%d", inv.ObservedMemTotalBytes, inv.ObservedMemAvailBytes)
	}
	if inv.ObservedMemTotalBytes == 0 && inv.Effective.MemoryTotalBytes.State != CapacityUnknown {
		t.Error("missing host memory total must leave effective total unknown")
	}
	for _, check := range []struct {
		name    string
		sample  CapacitySample
		legacy  int64
		divisor int64
	}{
		{"CPUCount", inv.Effective.CPUMillicores, int64(inv.CPUCount), 1000},
		{"MemTotalBytes", inv.Effective.MemoryTotalBytes, inv.MemTotalBytes, 1},
		{"MemAvailBytes", inv.Effective.MemoryAvailableBytes, inv.MemAvailBytes, 1},
	} {
		if len(check.sample.Sources) == 0 {
			t.Errorf("%s has no measurement provenance", check.name)
		}
		if check.sample.Value != nil && *check.sample.Value < 0 {
			t.Errorf("%s has a negative observed bound: %d", check.name, *check.sample.Value)
		}
		switch check.sample.State {
		case CapacityMeasured:
			if check.sample.Value == nil {
				t.Fatalf("%s is measured without a value", check.name)
			}
			if want := *check.sample.Value / check.divisor; check.legacy != want {
				t.Errorf("%s = %d, want measured effective value %d", check.name, check.legacy, want)
			}
		case CapacityUnknown:
			if len(check.sample.Issues) == 0 {
				t.Errorf("%s is unknown without a detection reason", check.name)
			}
			if check.legacy != 0 {
				t.Errorf("unknown %s advertised legacy capacity %d", check.name, check.legacy)
			}
		default:
			t.Errorf("%s has invalid effective state %q", check.name, check.sample.State)
		}
	}
	// Unknown completeness must retain the concrete bounds that were observed.
	// Measured values must obey those same ceilings, including a zero bound.
	runtimeBound := int64(inv.ObservedCPUCount) * 1000
	type observedBound struct {
		name           string
		value, maximum *int64
	}
	bounds := []observedBound{
		{"CPU/runtime", inv.Effective.CPUMillicores.Value, &runtimeBound},
		{"CPU/quota", inv.Effective.CPUMillicores.Value, inv.Effective.CPUQuotaMillicores.Value},
		{"memory/limit", inv.Effective.MemoryTotalBytes.Value, inv.Effective.MemoryLimitBytes.Value},
		{"available/total", inv.Effective.MemoryAvailableBytes.Value, inv.Effective.MemoryTotalBytes.Value},
	}
	if affinity := inv.Effective.AffinityCPUCount.Value; affinity != nil {
		maximum := *affinity * 1000
		bounds = append(bounds, observedBound{"CPU/affinity", inv.Effective.CPUMillicores.Value, &maximum})
	}
	if inv.ObservedMemTotalBytes > 0 {
		bounds = append(bounds, observedBound{"memory/host", inv.Effective.MemoryTotalBytes.Value, &inv.ObservedMemTotalBytes})
	}
	if inv.ObservedMemAvailBytes > 0 || inv.Effective.MemoryAvailableBytes.State == CapacityMeasured {
		bounds = append(bounds, observedBound{"available/host", inv.Effective.MemoryAvailableBytes.Value, &inv.ObservedMemAvailBytes})
	}
	for _, bound := range bounds {
		if bound.maximum != nil {
			if bound.value == nil {
				t.Errorf("%s lost its known observed bound %d", bound.name, *bound.maximum)
			} else if *bound.value > *bound.maximum {
				t.Errorf("%s exceeded its observed bound: value=%d maximum=%d", bound.name, *bound.value, *bound.maximum)
			}
		}
	}
	if (inv.Effective.AffinityCPUCount.State == CapacityUnknown || inv.Effective.CPUQuotaMillicores.State == CapacityUnknown) && inv.Effective.CPUMillicores.State != CapacityUnknown {
		t.Error("partial CPU evidence was promoted to measured effective capacity")
	}
	if inv.Effective.MemoryLimitBytes.State == CapacityUnknown && inv.Effective.MemoryTotalBytes.State != CapacityUnknown {
		t.Error("partial memory hierarchy was promoted to measured effective total")
	}
	if inv.Effective.MemoryTotalBytes.State == CapacityUnknown && inv.Effective.MemoryAvailableBytes.State != CapacityUnknown {
		t.Error("unknown effective total was promoted to measured availability")
	}
	t.Logf("CPU: %d cores", inv.CPUCount)
	t.Logf("Memory: %d / %d available", inv.MemAvailBytes, inv.MemTotalBytes)
}

func TestResourceInventory_Cache(t *testing.T) {
	ri := NewResourceInventory()
	ri.cacheTTL = time.Hour
	inv1, err := ri.Discover(context.Background())
	if err != nil || inv1 == nil {
		t.Fatalf("first Discover: inventory=%v error=%v", inv1, err)
	}
	refreshedAt := ri.lastRead
	before, err := json.Marshal(inv1)
	if err != nil {
		t.Fatal(err)
	}
	inv2, err := ri.Discover(context.Background())
	if err != nil || inv2 == nil {
		t.Fatalf("cached Discover: inventory=%v error=%v", inv2, err)
	}
	if inv1 == inv2 {
		t.Fatal("expected independent snapshots from the cache")
	}
	second, err := json.Marshal(inv2)
	if err != nil || string(second) != string(before) || !ri.lastRead.Equal(refreshedAt) {
		t.Fatalf("fresh cache did not preserve snapshot contents: error=%v", err)
	}
	// Serialized baseline values cannot alias a broken clone implementation.
	inv1.CPUCount, inv1.MemTotalBytes, inv1.MemAvailBytes = -1, -1, -1
	inv1.DiskTotal["resource-cache-test-only"] = -1
	inv1.DiskFree["resource-cache-test-only"] = -1
	inv1.DiskFSType["resource-cache-test-only"] = "changed"
	for _, sample := range []*CapacitySample{
		&inv1.Effective.CPUMillicores, &inv1.Effective.MemoryTotalBytes,
		&inv1.Effective.MemoryAvailableBytes, &inv1.Effective.AffinityCPUCount,
		&inv1.Effective.CPUQuotaMillicores, &inv1.Effective.MemoryLimitBytes,
	} {
		if sample.Value != nil {
			*sample.Value = -1
		}
		if len(sample.Sources) > 0 {
			sample.Sources[0] = "changed"
		}
		if len(sample.Issues) > 0 {
			sample.Issues[0] = "changed"
		}
	}
	if len(inv1.Effective.Limitations) == 0 {
		t.Fatal("snapshot omitted effective capacity limitations")
	}
	inv1.Effective.Limitations[0] = "changed"
	inv3, err := ri.Discover(context.Background())
	if err != nil || inv3 == nil || inv3 == inv1 || inv3 == inv2 || !ri.lastRead.Equal(refreshedAt) {
		t.Fatalf("cache did not return a fresh independent snapshot: error=%v", err)
	}
	for i, inv := range []*Inventory{inv2, inv3} {
		after, err := json.Marshal(inv)
		if err != nil || string(after) != string(before) {
			t.Errorf("mutating first result changed snapshot %d or the cache: error=%v", i+2, err)
		}
	}
}

func TestCPUManager_Basic(t *testing.T) {
	cm := NewCPUManager()
	percent, err := cm.UsagePercent(context.Background())
	if err != nil {
		t.Fatalf("UsagePercent: %v", err)
	}
	if len(percent) == 0 {
		t.Log("no CPU usage data")
	} else {
		for i, p := range percent {
			t.Logf("CPU %d: %.1f%%", i, p)
		}
	}
}

func TestCPUManager_Available(t *testing.T) {
	cm := NewCPUManager()
	avail := cm.Available()
	t.Logf("CPUManager available: %v", avail)
}

func TestMemoryManager_UsagePercent(t *testing.T) {
	mm := NewMemoryManager()
	pct, err := mm.UsagePercent()
	if err != nil {
		t.Fatalf("UsagePercent: %v", err)
	}
	if pct <= 0 || pct > 100 {
		t.Errorf("expected usage percent 0-100, got %.1f", pct)
	}
}

func TestMemoryManager_Pressure(t *testing.T) {
	mm := NewMemoryManager()
	pressure, err := mm.Pressure("")
	if err != nil {
		t.Logf("Pressure (expected on non-Linux): %v", err)
	}
	_ = pressure
}

func TestStorageManager_Mounts(t *testing.T) {
	sm := NewStorageManager()
	mounts, err := sm.Mounts()
	if err != nil {
		t.Fatalf("Mounts: %v", err)
	}
	if len(mounts) == 0 {
		t.Log("no mounts found")
	} else {
		t.Logf("found %d mounts", len(mounts))
		for _, m := range mounts {
			if m.TotalBytes <= 0 {
				t.Errorf("mount %s: expected TotalBytes > 0", m.Path)
			}
		}
	}
}

func TestStorageManager_DiskUsage(t *testing.T) {
	sm := NewStorageManager()
	usage, err := sm.DiskUsage("/")
	if err != nil {
		t.Fatalf("DiskUsage: %v", err)
	}
	if usage.Total <= 0 {
		t.Errorf("expected total > 0, got %d", usage.Total)
	}
}

func TestPolicyEngine_Admit_Empty(t *testing.T) {
	pe := NewPolicyEngine()
	result := pe.Admit(nil)
	if !result.Admitted {
		t.Error("expected admission with no policies")
	}
}

func TestPolicyEngine_Admit_Memory(t *testing.T) {
	pe := NewPolicyEngine()
	pe.AddPolicy(&Policy{
		Name:        "test",
		MemMaxBytes: 1024 * 1024 * 100, // 100MB
	})

	// Under limit
	result := pe.Admit([]ResourceQuantity{
		{Type: ResourceMemory, Value: 1024 * 1024 * 50, Unit: "bytes"},
	})
	if !result.Admitted {
		t.Errorf("expected admitted, got: %s", result.Reason)
	}

	// Over limit
	result = pe.Admit([]ResourceQuantity{
		{Type: ResourceMemory, Value: 1024 * 1024 * 200, Unit: "bytes"},
	})
	if result.Admitted {
		t.Error("expected rejection for over-limit memory request")
	}
}

func TestPolicyEngine_Admit_Disk(t *testing.T) {
	pe := NewPolicyEngine()
	pe.AddPolicy(&Policy{
		Name:         "disk-policy",
		DiskMaxBytes: 1024 * 1024 * 1024, // 1GB
	})

	result := pe.Admit([]ResourceQuantity{
		{Type: ResourceDisk, Value: 1024 * 1024 * 500, Unit: "bytes"},
	})
	if !result.Admitted {
		t.Errorf("expected admitted, got: %s", result.Reason)
	}

	result = pe.Admit([]ResourceQuantity{
		{Type: ResourceDisk, Value: 1024 * 1024 * 1024 * 2, Unit: "bytes"},
	})
	if result.Admitted {
		t.Error("expected rejection for over-limit disk request")
	}
}

func TestPolicyEngine_AddRemovePolicy(t *testing.T) {
	pe := NewPolicyEngine()
	pe.AddPolicy(&Policy{Name: "policy1"})
	pe.AddPolicy(&Policy{Name: "policy2"})

	if len(pe.Policies()) != 2 {
		t.Errorf("expected 2 policies, got %d", len(pe.Policies()))
	}

	pe.RemovePolicy("policy1")
	if len(pe.Policies()) != 1 {
		t.Errorf("expected 1 policy after removal, got %d", len(pe.Policies()))
	}

	// Removing non-existent should not panic
	pe.RemovePolicy("nonexistent")
}

func TestPolicyEngine_Admit_MultipleResources(t *testing.T) {
	pe := NewPolicyEngine()
	pe.AddPolicy(&Policy{
		Name:         "multi",
		MemMaxBytes:  1024 * 1024 * 100,
		DiskMaxBytes: 1024 * 1024 * 1024,
	})

	// Both under
	result := pe.Admit([]ResourceQuantity{
		{Type: ResourceMemory, Value: 1024 * 1024 * 50},
		{Type: ResourceDisk, Value: 1024 * 1024 * 500},
	})
	if !result.Admitted {
		t.Errorf("expected admitted, got: %s", result.Reason)
	}
}

func TestManager_Basic(t *testing.T) {
	rm := NewManager()
	if rm.CPU == nil || rm.Memory == nil || rm.Storage == nil || rm.Policy == nil || rm.Inventory == nil {
		t.Error("all sub-managers should be initialized")
	}
}

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		input int64
		want  string
	}{
		{0, "0 B"},
		{1, "1.0 B"},
		{1023, "1023.0 B"},
		{1024, "1.0 KB"},
		{1024 * 1024, "1.0 MB"},
		{1024 * 1024 * 1024, "1.0 GB"},
		{1024 * 1024 * 1024 * 1024, "1.0 TB"},
		{math.MaxInt64, "8.0 EB"}, // 2^63 / 2^60 = 8
	}
	for _, tt := range tests {
		got := FormatBytes(tt.input)
		if got != tt.want {
			t.Errorf("FormatBytes(%d) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestParseBytes(t *testing.T) {
	tests := []struct {
		input string
		want  int64
		ok    bool
	}{
		{"0", 0, true},
		{"1 B", 1, true},
		{"1 KB", 1024, true},
		{"1 MB", 1024 * 1024, true},
		{"1 GB", 1024 * 1024 * 1024, true},
		{"2.5 GB", int64(2.5 * 1024 * 1024 * 1024), true},
		{"invalid", 0, false},
		{"", 0, true},
	}
	for _, tt := range tests {
		got, err := ParseBytes(tt.input)
		if tt.ok && err != nil {
			t.Errorf("ParseBytes(%q): unexpected error: %v", tt.input, err)
		}
		if !tt.ok && err == nil {
			t.Errorf("ParseBytes(%q): expected error", tt.input)
		}
		if tt.ok && got != tt.want {
			t.Errorf("ParseBytes(%q) = %d, want %d", tt.input, got, tt.want)
		}
	}
}

func TestParseBytes_Units(t *testing.T) {
	tests := []struct {
		input string
		want  int64
	}{
		{"1k", 1024},
		{"1K", 1024},
		{"1m", 1024 * 1024},
		{"1G", 1024 * 1024 * 1024},
		{"1T", 1024 * 1024 * 1024 * 1024},
		{"1P", 1024 * 1024 * 1024 * 1024 * 1024},
	}
	for _, tt := range tests {
		got, err := ParseBytes(tt.input)
		if err != nil {
			t.Errorf("ParseBytes(%q): %v", tt.input, err)
		} else if got != tt.want {
			t.Errorf("ParseBytes(%q) = %d, want %d", tt.input, got, tt.want)
		}
	}
}

func TestResourceType_String(t *testing.T) {
	tests := []struct {
		rt   ResourceType
		want string
	}{
		{ResourceCPU, "cpu"},
		{ResourceMemory, "memory"},
		{ResourceDisk, "disk"},
		{ResourceNetwork, "network"},
		{ResourceFD, "fd"},
		{ResourceThread, "thread"},
		{ResourceProcess, "process"},
		{ResourceType(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.rt.String(); got != tt.want {
			t.Errorf("ResourceType(%d).String() = %q, want %q", tt.rt, got, tt.want)
		}
	}
}

func BenchmarkInventoryDiscovery(b *testing.B) {
	ri := NewResourceInventory()
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ri.Discover(ctx)
	}
}

func BenchmarkPolicyAdmit(b *testing.B) {
	pe := NewPolicyEngine()
	pe.AddPolicy(&Policy{
		Name:        "bench",
		MemMaxBytes: 1024 * 1024 * 1024,
	})
	resources := []ResourceQuantity{
		{Type: ResourceMemory, Value: 1024 * 1024 * 500},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pe.Admit(resources)
	}
}
