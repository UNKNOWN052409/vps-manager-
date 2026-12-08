package storage

import (
	"testing"
	"time"

	"github.com/omega-vps/protocol"
)

func TestNewConnectorManager(t *testing.T) {
	m := NewConnectorManager()
	if m == nil {
		t.Fatal("expected non-nil")
	}
}

func TestNewStorageController(t *testing.T) {
	s := NewStorageController(nil)
	if s == nil {
		t.Fatal("expected non-nil")
	}
}

func TestConnectorState(t *testing.T) {
	cs := ConnectorState{NodeID: "node-1", Status: "mounted"}
	if cs.NodeID != "node-1" {
		t.Errorf("NodeID = %q", cs.NodeID)
	}
	if cs.Status != "mounted" {
		t.Errorf("Status = %q", cs.Status)
	}
}

func TestMountConfigInit(t *testing.T) {
	mc := MountConfig{}
	t.Logf("MountConfig initialized, Mounts=%v", mc.Mounts)
}

func TestConnectorMountWithEmptyDriver(t *testing.T) {
	cm := NewConnectorManager()
	state, err := cm.Mount(protocol.StorageMount{ID: "mount-test"}, "node-1")
	if err == nil || state != nil {
		t.Fatal("empty driver must fail without a mounted state")
	}
}

// storageFixtureMount installs metadata for map operations without claiming a driver ran.
func storageFixtureMount(cm *ConnectorManager, id, node string) {
	cm.mounts[id] = &ConnectorState{Mount: protocol.StorageMount{ID: id, Driver: protocol.StorageS3}, NodeID: node, Status: "mounted"}
}

func TestConnectorMountAndUnmount(t *testing.T) {
	cm := NewConnectorManager()
	storageFixtureMount(cm, "m1", "n1")

	err := cm.Unmount("m1")
	if err != nil {
		t.Fatalf("Unmount failed: %v", err)
	}
	// After unmount, mount is deleted from map
	state := cm.GetMount("m1")
	if state != nil {
		t.Error("expected nil after unmount (mount deleted from map)")
	}
}

func TestConnectorUnmountNonExistent(t *testing.T) {
	cm := NewConnectorManager()
	err := cm.Unmount("does-not-exist")
	if err == nil {
		t.Error("expected error for non-existent mount")
	}
}

func TestConnectorListMounts(t *testing.T) {
	cm := NewConnectorManager()
	storageFixtureMount(cm, "m1", "n1")
	storageFixtureMount(cm, "m2", "n1")

	mounts := cm.ListMounts()
	if len(mounts) != 2 {
		t.Errorf("expected 2 mounts, got %d", len(mounts))
	}
}

func TestConnectorUnmountReducesList(t *testing.T) {
	cm := NewConnectorManager()
	storageFixtureMount(cm, "m1", "n1")
	storageFixtureMount(cm, "m2", "n1")
	cm.Unmount("m1")

	mounts := cm.ListMounts()
	if len(mounts) != 1 {
		t.Errorf("expected 1 mount after unmount, got %d", len(mounts))
	}
}

func TestConnectorGetMount(t *testing.T) {
	cm := NewConnectorManager()
	storageFixtureMount(cm, "m1", "n1")

	state := cm.GetMount("m1")
	if state == nil {
		t.Fatal("expected non-nil state")
	}
	if state.Mount.ID != "m1" {
		t.Errorf("expected ID m1, got %s", state.Mount.ID)
	}
	// Non-existent
	state = cm.GetMount("nope")
	if state != nil {
		t.Error("expected nil for non-existent mount")
	}
}

func TestConnectorStateTimestamps(t *testing.T) {
	now := time.Now()
	cs := ConnectorState{MountedAt: now}
	if !cs.MountedAt.Equal(now) {
		t.Error("MountedAt not preserved")
	}
}

func TestSaveLoadMounts(t *testing.T) {
	cm := NewConnectorManager()
	storageFixtureMount(cm, "m1", "n1")
	storageFixtureMount(cm, "m2", "n2")

	data, err := cm.SaveMounts()
	if err != nil {
		t.Fatalf("SaveMounts failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("expected non-empty save data")
	}

	cm2 := NewConnectorManager()
	if err := cm2.LoadMounts(data); err == nil {
		t.Fatal("LoadMounts must report disabled drivers")
	}
	if len(cm2.ListMounts()) != 0 {
		t.Fatal("failed mounts must not be acknowledged")
	}
}

func TestUnsupportedDriver(t *testing.T) {
	cm := NewConnectorManager()
	state, err := cm.Mount(protocol.StorageMount{ID: "bad", Driver: "nonexistent"}, "n1")
	if err == nil {
		t.Error("expected error for unsupported driver")
	}
	if state != nil {
		t.Error("expected nil state for unsupported driver")
	}
}

func TestLoadMountsEmpty(t *testing.T) {
	cm := NewConnectorManager()
	if err := cm.LoadMounts([]byte(`{}`)); err != nil {
		t.Fatalf("LoadMounts empty failed: %v", err)
	}
	if len(cm.ListMounts()) != 0 {
		t.Error("expected 0 mounts after loading empty config")
	}
}
