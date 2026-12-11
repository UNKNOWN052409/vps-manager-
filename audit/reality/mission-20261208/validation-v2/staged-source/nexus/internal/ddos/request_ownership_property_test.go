package ddos

import (
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConnectionLeaseFailedAcquireCannotReleaseOwner(t *testing.T) {
	const ip = "192.0.2.10"
	table := NewConnectionTable(1)
	owner := table.Acquire(ip)
	if owner == nil {
		t.Fatal("first acquire failed")
	}
	defer owner.Release()
	denied := table.Acquire(ip)
	if denied != nil {
		t.Fatal("acquire over the cap succeeded")
	}
	denied.Release()
	var zero ConnectionLease
	zero.Release()
	table.Disconnect(ip)
	if got := table.ActiveConns(ip); got != 1 {
		t.Fatalf("failed acquire or legacy disconnect released another owner: %d", got)
	}
	copyOfOwner := *owner
	copyOfOwner.Release()
	replacement := table.Acquire(ip)
	if replacement == nil {
		t.Fatal("released slot was not reusable")
	}
	defer replacement.Release()
	owner.Release()
	copyOfOwner.Release()
	if got := table.ActiveConns(ip); got != 1 {
		t.Fatalf("stale lease released its replacement: %d", got)
	}
}

func TestConnectionLeaseOwnershipModel(t *testing.T) {
	type heldLease struct {
		lease  *ConnectionLease
		ip     string
		active bool
	}
	for _, cap := range []int{1, 2, 7} {
		t.Run(fmt.Sprintf("cap_%d", cap), func(t *testing.T) {
			table := NewConnectionTable(cap)
			rng := rand.New(rand.NewSource(807))
			ips := []string{"192.0.2.1", "192.0.2.2", "2001:db8::1"}
			active := make(map[string]int)
			legacy := make(map[string]int)
			var held []heldLease
			for step := 0; step < 600; step++ {
				ip := ips[rng.Intn(len(ips))]
				switch rng.Intn(4) {
				case 0:
					lease := table.Acquire(ip)
					want := active[ip] < cap
					if (lease != nil) != want {
						t.Fatalf("step %d acquire allowed=%v want=%v", step, lease != nil, want)
					}
					if lease == nil {
						lease.Release()
					} else {
						held = append(held, heldLease{lease: lease, ip: ip, active: true})
						active[ip]++
					}
				case 1:
					if len(held) != 0 {
						item := &held[rng.Intn(len(held))]
						copyOfLease := *item.lease
						copyOfLease.Release()
						item.lease.Release()
						if item.active {
							active[item.ip]--
							item.active = false
						}
					}
				case 2:
					want := active[ip] < cap
					if got := table.Connect(ip); got != want {
						t.Fatalf("step %d legacy connect=%v want=%v", step, got, want)
					}
					if want {
						legacy[ip]++
						active[ip]++
					}
				case 3:
					table.Disconnect(ip)
					if legacy[ip] > 0 {
						legacy[ip]--
						active[ip]--
					}
				}
				for _, ip := range ips {
					if got := table.ActiveConns(ip); got != int64(active[ip]) {
						t.Fatalf("step %d IP %s active=%d want=%d", step, ip, got, active[ip])
					}
				}
			}
			for _, item := range held {
				item.lease.Release()
			}
			for _, ip := range ips {
				for n := 0; n < legacy[ip]; n++ {
					table.Disconnect(ip)
				}
				if got := table.ActiveConns(ip); got != 0 {
					t.Fatalf("IP %s leaked %d slots after cleanup", ip, got)
				}
			}
			if len(table.conns) != 0 || len(table.legacy) != 0 {
				t.Fatal("idle IP entries were not removed")
			}
		})
	}
}

func TestConnectionLeaseConcurrentLimitAndRelease(t *testing.T) {
	const cap, contenders = 7, 64
	const ip = "192.0.2.20"
	table := NewConnectionTable(cap)
	start := make(chan struct{})
	release := make(chan struct{})
	var attempts, workers sync.WaitGroup
	var admitted int64
	attempts.Add(contenders)
	workers.Add(contenders)
	for i := 0; i < contenders; i++ {
		go func() {
			defer workers.Done()
			<-start
			lease := table.Acquire(ip)
			if lease != nil {
				atomic.AddInt64(&admitted, 1)
			}
			attempts.Done()
			<-release
			if lease != nil {
				copyOfLease := *lease
				var calls sync.WaitGroup
				calls.Add(2)
				go func() { defer calls.Done(); copyOfLease.Release() }()
				go func() { defer calls.Done(); lease.Release() }()
				calls.Wait()
			} else {
				lease.Release()
			}
		}()
	}
	close(start)
	attempts.Wait()
	gotAdmitted, gotActive := atomic.LoadInt64(&admitted), table.ActiveConns(ip)
	close(release)
	workers.Wait()
	if gotAdmitted != cap || gotActive != cap {
		t.Fatalf("admitted=%d active=%d want=%d", gotAdmitted, gotActive, cap)
	}
	if got := table.ActiveConns(ip); got != 0 {
		t.Fatalf("concurrent cleanup leaked %d slots", got)
	}
}

func TestBeginRequestDenialRetainsOnlyExistingOwner(t *testing.T) {
	for _, kind := range []string{"blacklist", "request_rate", "token_bucket"} {
		t.Run(kind, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.MaxConnectionsPerIP = 2
			cfg.MaxRequestRate = 1000000
			cfg.RateLimitRate = 0.000000001
			cfg.RateLimitBurst = 1
			state := NewMiddlewareState(cfg)
			state.Start()
			defer state.Stop()
			const ip = "192.0.2.30"
			result, owner := state.BeginRequest(ip)
			if result.Action != ActionAllow || owner == nil {
				t.Fatalf("first request rejected: %+v", result)
			}
			defer owner.Release()
			want := ActionRateLimit
			switch kind {
			case "blacklist":
				state.blacklist.Block(ip, "fixture")
				want = ActionBlock
			case "request_rate":
				// Pin this fixture window so a scheduler pause cannot reset it.
				state.reqTracker.buckets[ip] = &rateBucket{
					windowStart: time.Now().Add(time.Hour), count: cfg.MaxRequestRate,
				}
			}
			result, denied := state.BeginRequest(ip)
			if result.Action != want || denied != nil {
				t.Fatalf("denial=%+v lease=%v want=%s", result, denied, want)
			}
			denied.Release()
			state.Disconnect(ip)
			if got := state.connTable.ActiveConns(ip); got != 1 {
				t.Fatalf("denial changed the other owner's slot: %d", got)
			}
			owner.Release()
			if got := state.connTable.ActiveConns(ip); got != 0 {
				t.Fatalf("owner cleanup leaked %d slots", got)
			}
		})
	}
}

func TestEvaluateRequestDoesNotRetainSlots(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxConnectionsPerIP = 1
	state := NewMiddlewareState(cfg)
	state.Start()
	defer state.Stop()
	for i := 0; i < 128; i++ {
		result := state.EvaluateRequest("192.0.2.40")
		if result.Action != ActionAllow {
			t.Fatalf("sequential request %d rejected: %+v", i, result)
		}
		if got := state.connTable.ActiveConns("192.0.2.40"); got != 0 {
			t.Fatalf("sequential evaluation %d leaked %d slots", i, got)
		}
	}
}
