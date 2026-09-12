package resource

import (
	"context"
	"math"
	"testing"
)

func TestResourceInventory_Discover(t *testing.T) {
	ri := NewResourceInventory()
	inv, err := ri.Discover(context.Background())
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	if inv.CPUCount <= 0 {
		t.Errorf("expected CPUCount > 0, got %d", inv.CPUCount)
	}
	if inv.MemTotalBytes <= 0 {
		t.Errorf("expected MemTotalBytes > 0, got %d", inv.MemTotalBytes)
	}
	if inv.MemAvailBytes <= 0 {
		t.Errorf("expected MemAvailBytes > 0, got %d", inv.MemAvailBytes)
	}
	t.Logf("CPU: %d cores", inv.CPUCount)
	t.Logf("Memory: %d / %d available", inv.MemAvailBytes, inv.MemTotalBytes)
}

func TestResourceInventory_Cache(t *testing.T) {
	ri := NewResourceInventory()
	inv1, _ := ri.Discover(context.Background())
	inv2, _ := ri.Discover(context.Background())
	if inv1 != inv2 {
		t.Error("expected cached inventory to be same pointer")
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
