package fleet_test

import (
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// TestManagerConcurrentHeartbeats simulates 500 nodes sending heartbeats concurrently.
func TestManagerConcurrentHeartbeats(t *testing.T) {
	dbPath := fmt.Sprintf("test_fleet_%d.db", time.Now().UnixNano())
	defer os.Remove(dbPath)
	defer os.Remove(dbPath + "-shm")
	defer os.Remove(dbPath + "-wal")

	mgr, err := fleet.NewManager(dbPath)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	numNodes := 500
	var wg sync.WaitGroup
	errs := make(chan error, numNodes)

	start := time.Now()

	for i := 0; i < numNodes; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			nodeID := fmt.Sprintf("chaos-node-%04d", id)
			group := "test"
			if id%2 == 0 {
				group = "web"
			} else {
				group = "db"
			}

			for j := 0; j < 3; j++ {
				func() {
					defer func() {
						if r := recover(); r != nil {
							errs <- fmt.Errorf("PANIC in heartbeat %s: %v", nodeID, r)
						}
					}()
					mgr.UpdateHeartbeat(
						nodeID, group, "linux", "ubuntu-24.04", "amd64",
						float64(id%100), float64(id*1024), 65536.0,
						uint64(id*100000), uint64(500*1024*1024),
						uint64(id*1000), uint64(id*2000),
						float64(id%20)/10.0, float64(id%10)/10.0, uint64(j*60),
						"10.0.0.1",
					)
				}()
			}
		}(i)
	}
	wg.Wait()
	close(errs)

	duration := time.Since(start)

	var panicCount int
	for err := range errs {
		if err != nil {
			panicCount++
			t.Error(err)
		}
	}

	status := mgr.GetFleetStatus()
	var alive, unknown int
	for _, s := range status {
		switch s {
		case fleet.StatusAlive:
			alive++
		case fleet.StatusUnknown:
			unknown++
		}
	}

	t.Logf("=== Race Test Results ===")
	t.Logf("Nodes:    %d simulated (3 heartbeats each)", numNodes)
	t.Logf("Duration: %v", duration)
	t.Logf("Panics:   %d", panicCount)
	t.Logf("Alive:    %d", alive)
	t.Logf("Unknown:  %d", unknown)

	if panicCount > 0 {
		t.Fatalf("Race condition detected: %d panics", panicCount)
	}
}

// TestRegistryConcurrentAccess tests concurrent reads on the registry.
func TestRegistryConcurrentAccess(t *testing.T) {
	reg := fleet.NewConnRegistry(10000)

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			_ = reg.GetConnectedIDs()
			_ = reg.Count()
		}(i)
	}
	wg.Wait()
	t.Log("Registry concurrent access: OK (no panic)")
}

func TestPruneHistoricalCrashedKeepsActiveNodes(t *testing.T) {
	dbPath := fmt.Sprintf("test_fleet_prune_%d.db", time.Now().UnixNano())
	defer os.Remove(dbPath)
	defer os.Remove(dbPath + "-shm")
	defer os.Remove(dbPath + "-wal")

	mgr, err := fleet.NewManager(dbPath)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	mgr.UpdateHeartbeat("alive", "default", "linux", "ubuntu", "amd64", 1, 1, 2, 1, 2, 0, 0, 0, 0, 1, "127.0.0.1")
	mgr.UpdateHeartbeat("stale", "default", "linux", "ubuntu", "amd64", 1, 1, 2, 1, 2, 0, 0, 0, 0, 1, "127.0.0.1")
	mgr.MarkCrashed("stale")

	// Force stale timestamp for the crashed node.
	stale := mgr.GetNode("stale")
	stale.LastSeen = time.Now().Add(-48 * time.Hour)
	// GetNode returns the live pointer intentionally; update under node lock through heartbeat-safe path is not exposed.

	pruned := mgr.PruneHistoricalCrashed(24*time.Hour, 10)
	if pruned != 1 {
		t.Fatalf("pruned=%d", pruned)
	}
	if mgr.GetNode("alive") == nil {
		t.Fatalf("alive node was pruned")
	}
	if mgr.GetNode("stale") != nil {
		t.Fatalf("stale crashed node still present")
	}
}
