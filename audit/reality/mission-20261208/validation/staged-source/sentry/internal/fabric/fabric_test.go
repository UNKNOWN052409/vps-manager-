package fabric

import (
	"context"
	"testing"

	"github.com/omega-vps/sentry/internal/filesystem"
	"github.com/omega-vps/sentry/internal/linux"
	"github.com/omega-vps/sentry/internal/resource"
)

func TestNew_AllNil(t *testing.T) {
	r := New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	if r == nil {
		t.Fatal("expected non-nil Runtime")
	}
	if r.Process != nil {
		t.Error("expected nil ProcessAPI")
	}
	if r.Task != nil {
		t.Error("expected nil TaskAPI")
	}
	if r.Resource != nil {
		t.Error("expected nil ResourceAPI")
	}
	if r.Network != nil {
		t.Error("expected nil NetworkAPI")
	}
	if r.Filesystem != nil {
		t.Error("expected nil FilesystemAPI")
	}
	if r.Monitor != nil {
		t.Error("expected nil MonitorAPI")
	}
	if r.Scheduler != nil {
		t.Error("expected nil SchedulerAPI")
	}
	if r.Policy != nil {
		t.Error("expected nil PolicyAPI")
	}
	if r.Health != nil {
		t.Error("expected nil HealthAPI")
	}
	if r.Linux != nil {
		t.Error("expected nil LinuxAPI")
	}
}

func TestAPIVersion(t *testing.T) {
	if v := APIVersion(); v != "1.0.0" {
		t.Errorf("expected '1.0.0', got %q", v)
	}
}

func TestVersion(t *testing.T) {
	if Version != "1.0.0" {
		t.Errorf("expected Version constant to be 1.0.0, got %s", Version)
	}
}

func TestResourceAPI_FormatBytes(t *testing.T) {
	api := &ResourceAPI{rm: nil}
	if s := api.FormatBytes(1024); s == "" {
		t.Error("expected non-empty formatted string")
	}
}

func TestNew_NilInterfaces(t *testing.T) {
	r := New(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	if r.Process != nil {
		t.Error("expected all nil APIs")
	}
}

func TestTypeChecks(t *testing.T) {
	_ = (*ProcessAPI)(nil)
	_ = (*TaskAPI)(nil)
	_ = (*ResourceAPI)(nil)
	_ = (*NetworkAPI)(nil)
	_ = (*FilesystemAPI)(nil)
	_ = (*MonitorAPI)(nil)
	_ = (*SchedulerAPI)(nil)
	_ = (*PolicyAPI)(nil)
	_ = (*HealthAPI)(nil)
	_ = (*LinuxAPI)(nil)
	_ = linux.FeatureCgroupsV2
	_ = filesystem.ReadOptions{}
}

func TestResourceAPICapacityPreservesCancellation(t *testing.T) {
	api := &ResourceAPI{rm: &resource.Manager{Inventory: resource.NewResourceInventory()}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	capacity, err := api.Capacity(ctx)
	if capacity != nil || err != context.Canceled {
		t.Fatalf("fabric manufactured capacity after cancellation: %+v %v", capacity, err)
	}
}
