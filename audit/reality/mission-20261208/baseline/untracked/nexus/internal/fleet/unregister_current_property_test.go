package fleet

import (
	"fmt"
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

func unregisterCurrentWithin(t *testing.T, r *ConnRegistry, conn *websocket.Conn, cleanup func(string)) bool {
	t.Helper()
	done := make(chan bool, 1)
	go func() { done <- r.UnregisterCurrent(conn, cleanup) }()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case result := <-done:
		return result
	case <-timer.C:
		t.Fatal("UnregisterCurrent blocked before bounded cleanup completed")
		return false
	}
}

// Generate removal orders, node counts, and per-connection pending workloads.
// Socket I/O is deliberately absent: this property exercises registry ownership.
func TestUnregisterCurrentGenerationOwnershipProperty(t *testing.T) {
	random := rand.New(rand.NewSource(73491))
	for wave := 0; wave < 32; wave++ {
		t.Run(fmt.Sprintf("wave-%02d", wave), func(t *testing.T) {
			n := 1 + wave%8
			r := NewConnRegistry(n)
			conns := make([]*websocket.Conn, n)
			channels := make([][]chan protocol.CommandResult, n)
			pending := 0
			for i := 0; i < n; i++ {
				conns[i] = &websocket.Conn{}
				nodeID := fmt.Sprintf("node-%d-%d", wave, i)
				if !r.Register(nodeID, conns[i]) {
					t.Fatal("initial registration rejected")
				}
				for j := 0; j < 1+(wave+i)%5; j++ {
					cmdID := fmt.Sprintf("cmd-%d-%d-%d", wave, i, j)
					ch := make(chan protocol.CommandResult, 1)
					channels[i] = append(channels[i], ch)
					r.pending[cmdID] = &pendingResult{ch: ch, cmdID: cmdID, nodeID: nodeID, conn: conns[i]}
					pending++
				}
			}
			for step, i := range random.Perm(n) {
				nodeID := fmt.Sprintf("node-%d-%d", wave, i)
				wantCount := int64(n - step - 1)
				wantPending := pending - len(channels[i])
				calls := 0
				callbackError := ""
				removed := unregisterCurrentWithin(t, r, conns[i], func(gotID string) {
					calls++
					if gotID != nodeID {
						callbackError = "callback used a non-owner node ID"
					}
					if r.mu.TryRLock() {
						r.mu.RUnlock()
						callbackError = "registry ownership lock released before cleanup"
					}
					if r.pendingMu.TryLock() {
						if len(r.pending) != wantPending {
							callbackError = "pending cancellation was not isolated"
						}
						r.pendingMu.Unlock()
					} else {
						callbackError = "pending lock held across cleanup"
					}
					if r.Count() != wantCount {
						callbackError = "count not updated before cleanup"
					}
				})
				if !removed || calls != 1 || callbackError != "" {
					t.Fatalf("step %d: removed=%v callbacks=%d error=%s", step, removed, calls, callbackError)
				}
				if r.PendingCount() != wantPending || r.Count() != wantCount {
					t.Fatal("removal changed unrelated state")
				}
				for _, ch := range channels[i] {
					select {
					case result := <-ch:
						if result.Success || result.CmdID == "" || result.Output != "connection disconnected" {
							t.Fatalf("bad cancellation: %+v", result)
						}
					default:
						t.Fatal("removed connection's pending command was not cancelled")
					}
				}
				pending = wantPending
				for _, rejected := range []*websocket.Conn{nil, &websocket.Conn{}, conns[i]} {
					if unregisterCurrentWithin(t, r, rejected, func(string) { calls++ }) {
						t.Fatal("non-owner cleanup accepted")
					}
				}
				if calls != 1 || r.Count() != wantCount || r.PendingCount() != pending {
					t.Fatal("retired/unknown cleanup changed state")
				}
				r.mu.RLock()
				for j, conn := range conns {
					if entry := r.byConn[conn]; entry != nil {
						if entry.NodeID != fmt.Sprintf("node-%d-%d", wave, j) || r.byID[entry.NodeID] != entry {
							t.Error("unrelated connection binding changed")
						}
					}
				}
				r.mu.RUnlock()
			}
			if r.Count() != 0 || r.PendingCount() != 0 {
				t.Fatal("generated sequence leaked ownership")
			}
		})
	}
}

func TestUnregisterCurrentRequiresBothOwnershipIndexes(t *testing.T) {
	for _, mismatch := range []string{"node-index", "entry-connection"} {
		t.Run(mismatch, func(t *testing.T) {
			r := NewConnRegistry(0)
			old, current := &websocket.Conn{}, &websocket.Conn{}
			oldEntry := &ConnEntry{NodeID: "target", Conn: old}
			currentEntry := &ConnEntry{NodeID: "target", Conn: current}
			r.byConn[old] = oldEntry
			r.byID["target"] = currentEntry
			if mismatch == "entry-connection" {
				r.byID["target"] = oldEntry
				oldEntry.Conn = current
			}
			r.current.Store(1)
			calls := 0
			if unregisterCurrentWithin(t, r, old, func(string) { calls++ }) || calls != 0 {
				t.Fatal("mismatched ownership accepted")
			}
			if r.byConn[old] != oldEntry || r.byID["target"] == nil || r.Count() != 1 {
				t.Fatal("rejected cleanup mutated registry")
			}
		})
	}
}

func TestUnregisterCurrentSerializesReplacementProperty(t *testing.T) {
	old, _ := resultOriginPair(t)
	replacement, _ := resultOriginPair(t)
	r := NewConnRegistry(1)
	if !r.Register("target", old) {
		t.Fatal("register old connection")
	}
	entered := make(chan bool, 1)
	release := make(chan struct{})
	var once sync.Once
	releaseCleanup := func() { once.Do(func() { close(release) }) }
	defer releaseCleanup()
	removed := make(chan bool, 1)
	state := "old"
	go func() {
		removed <- r.UnregisterCurrent(old, func(nodeID string) {
			held := !r.mu.TryRLock()
			if !held {
				r.mu.RUnlock()
			}
			entered <- held && nodeID == "target"
			<-release
			state = ""
		})
	}()
	select {
	case held := <-entered:
		if !held {
			t.Fatal("cleanup does not exclude replacement publication")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cleanup never entered")
	}
	started := make(chan struct{})
	registered := make(chan bool, 1)
	go func() {
		close(started)
		ok := r.Register("target", replacement)
		if ok {
			state = "replacement"
		}
		registered <- ok
	}()
	<-started
	releaseCleanup()
	select {
	case ok := <-removed:
		if !ok {
			t.Fatal("current owner was not removed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cleanup did not release ownership lock")
	}
	select {
	case ok := <-registered:
		if !ok {
			t.Fatal("replacement registration rejected")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("replacement registration blocked after cleanup")
	}
	calls := 0
	if unregisterCurrentWithin(t, r, old, func(string) { calls++; state = "" }) || calls != 0 {
		t.Fatal("retired connection cleaned replacement")
	}
	if state != "replacement" || r.Count() != 1 {
		t.Fatal("replacement state was lost")
	}
	r.mu.RLock()
	entry := r.byID["target"]
	bound := entry != nil && entry.Conn == replacement && r.byConn[replacement] == entry
	r.mu.RUnlock()
	if !bound {
		t.Fatal("replacement does not own both registry indexes")
	}
	// Preserve source compatibility and exactly-once counting for existing callers.
	r.Unregister(replacement)
	r.Unregister(replacement)
	if r.Count() != 0 {
		t.Fatal("legacy Unregister contract changed")
	}
}
