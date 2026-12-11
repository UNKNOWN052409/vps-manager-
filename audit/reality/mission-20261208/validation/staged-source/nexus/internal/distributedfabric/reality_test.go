package distributedfabric

import (
	"fmt"
	"math/rand"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOwnersPreferAllAvailableOnlineNodes(t *testing.T) {
	// Construct the order directly so this also covers an offline third slot
	// followed by a live fourth slot, regardless of the hash implementation.
	r := NewRing()
	for i := range 4 {
		id := fmt.Sprint(i)
		r.nodes[id] = &RingNode{ID: id, Online: i != 2}
		r.slots = append(r.slots, RingSlot{Hash: uint32(i), Owner: id})
	}
	for i := range 200 {
		owners := r.GetOwners(fmt.Sprint(i))
		if len(owners) != 3 {
			t.Fatalf("expected three owners, got %v", owners)
		}
		for _, owner := range owners {
			if !r.nodes[owner].Online {
				t.Fatalf("offline owner selected with three online nodes: %v", owners)
			}
		}
	}
}

func TestRingMembershipProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(49271))
	for population := 1; population <= 12; population++ {
		forward, reverse := NewRing(), NewRing()
		for i := range population {
			forward.AddNode(fmt.Sprint(i), "unused", i+1)
			reverse.AddNode(fmt.Sprint(population-1-i), "unused", population-i)
		}
		for i := range population {
			if rng.Intn(2) == 0 {
				forward.MarkOffline(fmt.Sprint(i))
				reverse.MarkOffline(fmt.Sprint(i))
			}
		}
		for i := range 128 {
			key := fmt.Sprintf("%d/%d", population, i)
			owners := forward.GetOwners(key)
			if !reflect.DeepEqual(owners, reverse.GetOwners(key)) {
				t.Fatalf("membership insertion order changed placement: %s", key)
			}
			if len(owners) != min(population, ReplicationFactor) {
				t.Fatalf("wrong owner count: population=%d owners=%v", population, owners)
			}
			seen := make(map[string]bool)
			online := 0
			for _, owner := range owners {
				if seen[owner] || forward.nodes[owner] == nil {
					t.Fatalf("duplicate or unknown owner: %v", owners)
				}
				seen[owner] = true
				if forward.nodes[owner].Online {
					online++
				}
			}
			if online != min(forward.OnlineCount(), ReplicationFactor) {
				t.Fatalf("online nodes skipped: %v", owners)
			}
		}
	}
}

func TestConcurrentRingLookupStatsAndMembership(t *testing.T) {
	r := NewRing()
	r.AddNode("stable", "unused", 1)
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Go(func() {
			for i := range 400 {
				r.GetOwners(fmt.Sprintf("%d/%d", worker, i))
				r.Stats()
			}
		})
	}
	wg.Go(func() {
		for range 30 {
			r.MarkOffline("stable")
			r.MarkOnline("stable")
			r.AddNode("changing", "unused", 1)
			r.RemoveNode("changing")
		}
	})
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("ring readers and writers did not finish")
	}
	if got := r.Stats()["total_keys_placed"]; got != int64(8*400) {
		t.Fatalf("lookup accounting lost updates: %v", got)
	}
}

func TestGCReferenceSequenceAgainstModel(t *testing.T) {
	g := NewGC()
	model := make(map[string]int)
	marked := make(map[string]bool)
	rng := rand.New(rand.NewSource(27491))
	for step := range 4096 {
		key := fmt.Sprint(rng.Intn(12))
		switch rng.Intn(4) {
		case 0:
			g.Retain(key)
			model[key]++
			delete(marked, key)
		case 1:
			want := model[key] == 1
			if model[key] > 0 {
				model[key]--
				if want {
					marked[key] = true
				}
			}
			if got := g.Release(key); got != want {
				t.Fatalf("step %d release(%s)=%v want %v", step, key, got, want)
			}
		case 2:
			g.MarkForCollection(key)
			if model[key] == 0 {
				marked[key] = true
			}
		case 3:
			if got := g.Collect(); got != len(marked) {
				t.Fatalf("step %d collected=%d want %d", step, got, len(marked))
			}
			clear(marked)
		}
	}
}

func TestGCCollectorRegistrationDuringCollection(t *testing.T) {
	g := NewGC()
	var callbacks atomic.Int64
	g.RegisterCollector(func() { callbacks.Add(1) })
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 100 {
			g.RegisterCollector(func() { callbacks.Add(1) })
		}
	})
	wg.Go(func() {
		for i := range 100 {
			g.Retain(fmt.Sprint(i))
			g.Release(fmt.Sprint(i))
			g.Collect()
		}
	})
	wg.Wait()
	if callbacks.Load() < 100 {
		t.Fatal("registered collector was skipped")
	}
}
