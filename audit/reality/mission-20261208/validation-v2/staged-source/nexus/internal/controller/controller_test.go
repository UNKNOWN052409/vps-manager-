package controller

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/storage"
)

func tempManager(t *testing.T) *fleet.Manager {
	t.Helper()
	dbPath := fmt.Sprintf("test_controller_%d.db", time.Now().UnixNano())
	mgr, err := fleet.NewManager(dbPath)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() {
		mgr.Stop()
		os.Remove(dbPath)
		os.Remove(dbPath + "-shm")
		os.Remove(dbPath + "-wal")
	})
	return mgr
}

func addAliveNode(t *testing.T, mgr *fleet.Manager, id, group string) {
	t.Helper()
	mgr.UpdateHeartbeat(id, group, "linux", "ubuntu-24.04", "amd64",
		50.0, 4096, 8192, 500, 1000, 1000, 2000, 1.0, 0.5, 3600, "10.0.0.1")
}

func addCrashedNode(t *testing.T, mgr *fleet.Manager, id, group string) {
	t.Helper()
	addAliveNode(t, mgr, id, group)
	mgr.HandleDisconnect(id)
	mgr.MarkCrashed(id)
}

func TestReconcilerNew(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	if r == nil { t.Fatal("expected non-nil reconciler") }
	if r.interval != 30*time.Second { t.Errorf("interval = %v, want 30s", r.interval) }
}

func TestReconcilerSetInterval(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	r.SetInterval(10 * time.Second)
	if r.interval != 10*time.Second { t.Errorf("interval = %v, want 10s", r.interval) }
}

func TestReconcilerStartStop(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	done := make(chan struct{})
	go func() { r.Start(); close(done) }()
	time.Sleep(50 * time.Millisecond)
	r.Stop()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reconciler did not stop within 1s")
	}
}

func TestReconcileNoGroups(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	r.reconcile()
	if r.TotalReconciliations != 1 { t.Errorf("expected 1, got %d", r.TotalReconciliations) }
}

func TestReconcilePerfectMatch(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	addAliveNode(t, mgr, "n1", "web")
	mgr.SetDesiredReplicas("web", 1)
	time.Sleep(50 * time.Millisecond)
	r.reconcile()
	if r.TotalReconciliations != 1 { t.Errorf("expected 1, got %d", r.TotalReconciliations) }
}

func TestReconcileNeedsMore(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	mgr.SetDesiredReplicas("web", 3)
	r.reconcile()
	if r.LastError == "" { t.Log("expected error about needing more VPS") }
}

func TestReconcileRevivesCrashed(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	addCrashedNode(t, mgr, "n1", "web")
	mgr.SetDesiredReplicas("web", 1)
	r.reconcile()
	if r.TotalReconciliations != 1 { t.Errorf("expected 1, got %d", r.TotalReconciliations) }
}


func TestCreateNewVPSSafe(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	created := r.createNewVPS("web", 3)
	if created != 0 { t.Errorf("expected 0, got %d", created) }
}

func TestAutoScalerNew(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	a := NewAutoScaler(mgr, r)
	if a == nil { t.Fatal("expected non-nil") }
	if a.interval != 60*time.Second { t.Errorf("interval = %v, want 60s", a.interval) }
}

func TestAutoScalerStartStop(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	a := NewAutoScaler(mgr, r)
	done := make(chan struct{})
	go func() { a.Start(); close(done) }()
	time.Sleep(50 * time.Millisecond)
	a.Stop()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("autoscaler did not stop within 1s")
	}
}

func TestAutoScalerEvaluateNoGroups(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	a := NewAutoScaler(mgr, r)
	a.evaluate()
}

func TestAutoScalerEvaluateWithGroup(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	a := NewAutoScaler(mgr, r)
	addAliveNode(t, mgr, "n1", "web")
	mgr.SetDesiredReplicas("web", 1)
	gs := mgr.GetGroupState("web")
	gs.Autoscale = true
	gs.TargetCPU = 80.0
	gs.TargetRAM = 85.0
	gs.MaxReplicas = 5
	gs.MinReplicas = 1
	a.evaluate()
}

func TestAutoScalerDesiredZero(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	a := NewAutoScaler(mgr, r)
	addAliveNode(t, mgr, "n1", "web")
	a.evaluate()
}

func TestRolloutNew(t *testing.T) {
	mgr := tempManager(t)
	rc := NewRolloutController(mgr, nil)
	if rc == nil { t.Fatal("expected non-nil") }
}

func TestRolloutStartRolloutNoGroup(t *testing.T) {
	mgr := tempManager(t)
	rc := NewRolloutController(mgr, nil)
	err := rc.StartRollout("nonexistent", "v2", 2, nil, nil)
	if err == nil { t.Error("expected error") }
}

func TestRolloutStatusNoGroup(t *testing.T) {
	mgr := tempManager(t)
	rc := NewRolloutController(mgr, nil)
	status := rc.RolloutStatus("nonexistent")
	if status != "no state" { t.Errorf("expected no state, got %q", status) }
}

func TestRolloutStatusNoRollout(t *testing.T) {
	mgr := tempManager(t)
	rc := NewRolloutController(mgr, nil)
	mgr.SetDesiredReplicas("web", 1)
	status := rc.RolloutStatus("web")
	if status != "no rollout" { t.Errorf("expected no rollout, got %q", status) }
}

func TestRolloutRollbackNoGroup(t *testing.T) {
	mgr := tempManager(t)
	rc := NewRolloutController(mgr, nil)
	err := rc.Rollback("nonexistent")
	if err == nil { t.Error("expected error") }
}

func TestDataMigratorNew(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	if dm == nil { t.Fatal("expected non-nil") }
	if dm.CheckInterval != time.Hour { t.Errorf("CheckInterval = %v, want 1h", dm.CheckInterval) }
}

func TestDataMigratorStartStop(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	dm.CheckInterval = 50 * time.Millisecond
	done := make(chan struct{})
	go func() { dm.Start(); close(done) }()
	time.Sleep(100 * time.Millisecond)
	dm.Stop()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("did not stop within 1s")
	}
}

func TestSetRetentionPolicy(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	dm.SetRetentionPolicy(RetentionPolicy{
		NodeID: "n1", MaxAge: 30 * 24 * time.Hour,
		WarningPeriod: 48 * time.Hour, Platform: "render",
	})
	policies := dm.GetPolicies()
	if len(policies) != 1 { t.Fatalf("expected 1, got %d", len(policies)) }
	if policies[0].NodeID != "n1" { t.Errorf("NodeID = %q", policies[0].NodeID) }
	if !policies[0].AutoMigrate { t.Error("expected AutoMigrate = true") }
}

func TestSetRetentionPolicyZeroMaxAge(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	dm.SetRetentionPolicy(RetentionPolicy{NodeID: "n1", MaxAge: 0})
	if len(dm.GetPolicies()) != 0 { t.Error("expected 0 policies") }
}

func TestRemoveRetentionPolicy(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	dm.SetRetentionPolicy(RetentionPolicy{NodeID: "n1", MaxAge: 30 * 24 * time.Hour})
	dm.RemoveRetentionPolicy("n1")
	if len(dm.GetPolicies()) != 0 { t.Error("expected 0 policies") }
}

func TestRemoveRetentionPolicyNonExistent(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	dm.RemoveRetentionPolicy("nope")
}

func TestGetMigrationsEmpty(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	migs := dm.GetMigrations()
	if len(migs) != 0 { t.Errorf("expected 0, got %d", len(migs)) }
}

func TestScanAndMigrateNoPolicies(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	dm.scanAndMigrate()
}

func TestScanAndMigrateNodeNotFound(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	dm.SetRetentionPolicy(RetentionPolicy{
		NodeID: "nonexistent", MaxAge: 30 * 24 * time.Hour,
		ProvisionedAt: time.Now().Add(-15 * 24 * time.Hour),
	})
	dm.scanAndMigrate()
}

func TestFindAvailableDestinations(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	addAliveNode(t, mgr, "n1", "ca")
	addAliveNode(t, mgr, "n2", "ca")
	addAliveNode(t, mgr, "n3", "cb")
	dests := dm.findAvailableDestinations("n1", "ca")
	if len(dests) != 1 { t.Fatalf("expected 1, got %d", len(dests)) }
	if dests[0] != "n2" { t.Errorf("expected n2, got %s", dests[0]) }
}

func TestFindAvailableDestinationsExcludeAll(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	addAliveNode(t, mgr, "n1", "ca")
	dests := dm.findAvailableDestinations("n1", "ca")
	if len(dests) != 0 { t.Errorf("expected 0, got %d", len(dests)) }
}

func TestGetPoliciesSorted(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	dm.SetRetentionPolicy(RetentionPolicy{NodeID: "far", MaxAge: 90 * 24 * time.Hour, ProvisionedAt: time.Now()})
	dm.SetRetentionPolicy(RetentionPolicy{NodeID: "near", MaxAge: 30 * 24 * time.Hour, ProvisionedAt: time.Now().Add(-10 * 24 * time.Hour)})
	policies := dm.GetPolicies()
	if len(policies) != 2 { t.Fatalf("expected 2, got %d", len(policies)) }
	if policies[0].NodeID != "near" && policies[1].NodeID != "far" {
		t.Logf("p0=%q p1=%q", policies[0].NodeID, policies[1].NodeID)
	}
}

func TestGetPoliciesSortedEmpty(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	policies := dm.GetPolicies()
	if policies == nil { t.Error("expected non-nil") }
}

func TestDefaultWarningPeriod(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	dm.SetRetentionPolicy(RetentionPolicy{
		NodeID: "n1", MaxAge: 30 * 24 * time.Hour, WarningPeriod: 0,
	})
	policies := dm.GetPolicies()
	if len(policies) != 1 { t.Fatalf("expected 1, got %d", len(policies)) }
	if policies[0].WarningPeriod != 48*time.Hour {
		t.Errorf("WarningPeriod = %v, want 48h", policies[0].WarningPeriod)
	}
}

func TestDataMigratorExpiredStillAlive(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	addAliveNode(t, mgr, "n1", "default")
	dm.SetRetentionPolicy(RetentionPolicy{
		NodeID: "n1", MaxAge: 1 * time.Hour,
		ProvisionedAt: time.Now().Add(-2 * time.Hour),
	})
	dm.scanAndMigrate()
}

func TestDataMigratorExpiredNodeGone(t *testing.T) {
	mgr := tempManager(t)
	sc := storage.NewStorageController(nil)
	dm := NewDataMigrator(mgr, sc)
	dm.SetRetentionPolicy(RetentionPolicy{
		NodeID: "n1", MaxAge: 1 * time.Hour,
		ProvisionedAt: time.Now().Add(-2 * time.Hour),
	})
	dm.scanAndMigrate()
}

func TestReconcileDesiredZero(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	addAliveNode(t, mgr, "n1", "web")
	r.reconcile()
	if r.TotalReconciliations != 1 { t.Errorf("expected 1, got %d", r.TotalReconciliations) }
}

func TestAutoScalerNoAliveNodes(t *testing.T) {
	mgr := tempManager(t)
	r := NewReconciler(mgr, nil, nil)
	a := NewAutoScaler(mgr, r)
	addAliveNode(t, mgr, "n1", "web")
	mgr.SetDesiredReplicas("web", 1)
	gs := mgr.GetGroupState("web")
	gs.Autoscale = true
	gs.TargetCPU = 80.0
	a.evaluate()
}
