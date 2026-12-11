package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Generated records exercise every API field, optional config, health counters,
// and isolation in both directions without relying on goroutine scheduling.
func TestDeploymentSnapshotOwnershipProperty(t *testing.T) {
	empty := NewEngine(nil)
	if empty.Status() != nil || empty.DeploymentByID("missing") != nil || len(empty.ListDeployments()) != 0 {
		t.Fatal("empty engine must preserve nil lookups and an empty list")
	}

	rng := rand.New(rand.NewSource(0x5a09))
	for sample := 0; sample < 128; sample++ {
		input := snapshotPropertyConfig(rng)
		wantConfig := *input
		e := NewEngine(input)
		*input = Config{TargetBaseURL: "caller-owned"}
		if e.cfg == input || *e.cfg != wantConfig {
			t.Fatalf("sample %d: engine retained caller-owned config", sample)
		}
		config := wantConfig
		live := &Deployment{
			ID:         fmt.Sprintf("deployment-%d", sample),
			Version:    fmt.Sprintf("release-%x", rng.Uint64()),
			Status:     DeploymentStatus(rng.Intn(6)),
			Strategy:   Strategy(rng.Intn(3)),
			StartedAt:  time.Unix(rng.Int63n(1<<30), rng.Int63n(1e9)),
			EndedAt:    time.Unix(rng.Int63n(1<<30), rng.Int63n(1e9)),
			cfg:        &config,
			healthPass: rng.Int63n(1 << 20),
			healthFail: rng.Int63n(1 << 20),
			cancel:     func() {},
		}
		if sample%8 == 0 {
			live.cfg = nil
			live.EndedAt = time.Time{}
		}
		e.deployments[live.ID] = live
		e.active = live
		readAll := func() []*Deployment {
			listed := e.ListDeployments()
			if len(listed) != 1 {
				t.Fatalf("sample %d: list has %d records, want 1", sample, len(listed))
			}
			return []*Deployment{e.DeploymentByID(live.ID), e.Status(), listed[0]}
		}
		want := snapshotPropertyValueOf(t, live)
		snapshots := append(readAll(), readAll()...)
		seen := map[*Deployment]bool{live: true}
		seenConfig := map[*Config]bool{live.cfg: true, e.cfg: true, input: true}
		for i, d := range snapshots {
			snapshotPropertyAssert(t, d, want)
			if seen[d] || (d.cfg != nil && seenConfig[d.cfg]) {
				t.Fatalf("sample %d, snapshot %d: API results share record or config ownership", sample, i)
			}
			seen[d] = true
			seenConfig[d.cfg] = true
		}

		live.mu.Lock()
		live.Version += "-engine-update"
		live.Status = DeploymentStatus((int(live.Status) + 1) % 6)
		live.EndedAt = live.StartedAt.Add(time.Minute)
		if live.cfg != nil {
			live.cfg.HealthCheckEndpoint += "/engine-update"
			live.cfg.RollbackOnFailure = !live.cfg.RollbackOnFailure
		}
		live.mu.Unlock()
		atomic.AddInt64(&live.healthPass, 1)
		atomic.AddInt64(&live.healthFail, 2)
		updated := snapshotPropertyValueOf(t, live)
		previous := make([]snapshotPropertyValue, len(snapshots))
		for i, d := range snapshots {
			snapshotPropertyAssert(t, d, want)
			previous[i] = want
		}
		for i, d := range snapshots {
			snapshotPropertyMutate(d)
			previous[i] = snapshotPropertyValueOf(t, d)
			for j, other := range snapshots {
				snapshotPropertyAssert(t, other, previous[j])
			}
			for _, fresh := range readAll() {
				snapshotPropertyAssert(t, fresh, updated)
			}
			if *e.cfg != wantConfig {
				t.Fatalf("sample %d, snapshot %d: caller mutation changed engine config", sample, i)
			}
		}
	}
}

// Gate real lifecycle execution at Provision, then retain API and Actor results
// across health checking and activation/rollback. No sleeps establish ordering.
func TestStartDeploymentSnapshotLifecycleProperty(t *testing.T) {
	for _, strategy := range []Strategy{StrategyBlueGreen, StrategyCanary, StrategyRolling} {
		for _, healthy := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/healthy=%t", strategy, healthy), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				release := make(chan struct{})
				var releaseOnce sync.Once
				proceed := func() { releaseOnce.Do(func() { close(release) }) }
				defer proceed()
				actor := &snapshotPropertyActor{calls: make(chan snapshotPropertyCall, 3), release: release}
				cfg := DefaultConfig()
				cfg.HealthCheckInterval = 50 * time.Millisecond
				cfg.MinHealthCheckSamples = 1
				e := NewEngine(cfg)
				checked := make(chan string, 1)
				e.HealthCheckFn = func(_ context.Context, endpoint string) HealthResult {
					// Record the first probe; final counters assert exactly one call.
					select {
					case checked <- endpoint:
					default:
					}
					return HealthResult{Passed: healthy, Error: "generated health result"}
				}
				e.SetActor(actor)
				initial, err := e.StartDeployment("snapshot-release", strategy)
				if err != nil {
					t.Fatalf("StartDeployment: %v", err)
				}
				id := initial.ID
				e.mu.Lock()
				live := e.deployments[id]
				e.mu.Unlock()
				defer live.cancel()
				waitCall := func() snapshotPropertyCall {
					select {
					case call := <-actor.calls:
						return call
					case <-ctx.Done():
						t.Fatalf("waiting for Actor callback: %v", ctx.Err())
						return snapshotPropertyCall{}
					}
				}
				provision := waitCall()
				if provision.phase != "provision" || provision.deployment.Status != StatusDeploying {
					t.Fatalf("unexpected provisioning phase: %s", provision.phase)
				}
				if initial.Status != StatusPending || !initial.EndedAt.IsZero() {
					t.Fatalf("StartDeployment result changed during provisioning: %s", initial.Status)
				}
				if initial.cfg == live.cfg || initial.cfg == e.cfg || live.cfg == e.cfg {
					t.Fatal("start result, deployment, and engine must own separate configs")
				}
				if e.Status() != nil {
					t.Fatal("deployment became active before health checking and activation")
				}
				retained := []*Deployment{initial, provision.deployment, e.DeploymentByID(id), e.ListDeployments()[0]}
				values := make([]snapshotPropertyValue, len(retained))
				for i, d := range retained {
					values[i] = snapshotPropertyValueOf(t, d)
					snapshotPropertyAssert(t, d, values[i])
				}
				proceed()
				last := waitCall()
				wantPhase, wantStatus, wantCallbackStatus := "activate", StatusActive, StatusTesting
				if !healthy {
					wantPhase, wantStatus, wantCallbackStatus = "rollback", StatusRolledBack, StatusFailed
				}
				if last.phase != wantPhase || last.deployment.Status != wantCallbackStatus {
					t.Fatalf("callback = %s/%s, want %s/%s", last.phase, last.deployment.Status, wantPhase, wantCallbackStatus)
				}
				lastValue := snapshotPropertyValueOf(t, last.deployment)
				select {
				case <-provision.ctx.Done(): // The engine cancels only after its final status update.
				case <-ctx.Done():
					t.Fatalf("waiting for deployment completion: %v", ctx.Err())
				}
				select {
				case endpoint := <-checked:
					if endpoint != cfg.HealthCheckEndpoint {
						t.Fatalf("health endpoint = %q, want %q", endpoint, cfg.HealthCheckEndpoint)
					}
				default:
					t.Fatal("deployment completed without a health check")
				}
				select {
				case call := <-actor.calls:
					t.Fatalf("unexpected extra Actor callback: %s", call.phase)
				default:
				}
				final := e.DeploymentByID(id)
				if final.Status != wantStatus || final.EndedAt.IsZero() || final.Version != "snapshot-release" || final.Strategy != strategy {
					t.Fatalf("unexpected final deployment: %s", snapshotPropertyValueOf(t, final).wire)
				}
				if final.healthPass+final.healthFail != 1 || (healthy && final.healthPass != 1) || (!healthy && final.healthFail != 1) {
					t.Fatalf("unexpected health counts: %d passed, %d failed", final.healthPass, final.healthFail)
				}
				for i, d := range retained {
					snapshotPropertyAssert(t, d, values[i])
				}
				snapshotPropertyAssert(t, last.deployment, lastValue)
				finalValue := snapshotPropertyValueOf(t, final)
				if active := e.Status(); healthy {
					snapshotPropertyAssert(t, active, finalValue)
				} else if active != nil {
					t.Fatal("failed deployment must not become active")
				}
				for _, d := range append(retained, last.deployment, final) {
					snapshotPropertyMutate(d)
					snapshotPropertyAssert(t, e.DeploymentByID(id), finalValue)
				}
			})
		}
	}
}

// A writer changes correlated fields under the record lock while every lookup
// API reads them. This also exercises race detection of copies made unlocked.
func TestDeploymentSnapshotConcurrentCoherence(t *testing.T) {
	e := NewEngine(nil)
	epoch := time.Unix(1700000000, 0)
	live := &Deployment{ID: "concurrent", Version: "generation-0", EndedAt: epoch, cfg: DefaultConfig()}
	e.deployments[live.ID], e.active = live, live
	start, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		<-start
		for generation := 1; generation <= 512; generation++ {
			live.mu.Lock()
			live.Version = fmt.Sprintf("generation-%d", generation)
			live.Status = DeploymentStatus(generation % 6)
			live.EndedAt = epoch.Add(time.Duration(generation))
			live.mu.Unlock()
			atomic.AddInt64(&live.healthPass, 1)
			atomic.AddInt64(&live.healthFail, 1)
		}
	}()
	close(start)
	defer func() { <-done }()
	for sample := 0; sample < 512; sample++ {
		for _, d := range []*Deployment{e.DeploymentByID(live.ID), e.Status(), e.ListDeployments()[0]} {
			generation := int(d.EndedAt.Sub(epoch))
			if d.Version != fmt.Sprintf("generation-%d", generation) || d.Status != DeploymentStatus(generation%6) {
				t.Fatalf("incoherent snapshot: %s", snapshotPropertyValueOf(t, d).wire)
			}
			snapshotPropertyAssert(t, d, snapshotPropertyValueOf(t, d))
		}
	}
}

type snapshotPropertyValue struct {
	wire                   string
	config                 Config
	hasConfig              bool
	healthPass, healthFail int64
}

func snapshotPropertyValueOf(t *testing.T, d *Deployment) snapshotPropertyValue {
	t.Helper()
	if d == nil {
		t.Fatal("expected deployment snapshot")
	}
	wire, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("marshal deployment: %v", err)
	}
	value := snapshotPropertyValue{wire: string(wire), healthPass: atomic.LoadInt64(&d.healthPass), healthFail: atomic.LoadInt64(&d.healthFail)}
	if d.cfg != nil {
		value.hasConfig, value.config = true, *d.cfg
	}
	return value
}

func snapshotPropertyAssert(t *testing.T, d *Deployment, want snapshotPropertyValue) {
	t.Helper()
	if got := snapshotPropertyValueOf(t, d); got != want {
		t.Fatalf("snapshot changed: got %+v, want %+v", got, want)
	}
	if d.cancel != nil || !d.mu.TryLock() {
		t.Fatal("snapshot retained cancellation or a locked mutex")
	}
	d.mu.Unlock()
}

func snapshotPropertyMutate(d *Deployment) {
	d.ID, d.Version = "caller-id", "caller-version"
	d.Status, d.Strategy = StatusFailed, StrategyRolling
	d.StartedAt, d.EndedAt = time.Time{}, time.Time{}
	if d.cfg != nil {
		*d.cfg = Config{TargetBaseURL: "caller-config"}
	}
	atomic.StoreInt64(&d.healthPass, -1)
	atomic.StoreInt64(&d.healthFail, -2)
}

func snapshotPropertyConfig(rng *rand.Rand) *Config {
	return &Config{
		Strategy:              Strategy(rng.Intn(3)),
		TargetBaseURL:         fmt.Sprintf("http://127.0.0.1:%d", 1024+rng.Intn(60000)),
		HealthCheckEndpoint:   fmt.Sprintf("/health/%x", rng.Uint64()),
		HealthCheckInterval:   time.Duration(1+rng.Intn(1000)) * time.Millisecond,
		HealthCheckTimeout:    time.Duration(1+rng.Intn(1000)) * time.Millisecond,
		RequiredSuccessRate:   float64(rng.Intn(101)) / 100,
		MinHealthCheckSamples: 1 + rng.Intn(100),
		RollbackOnFailure:     rng.Intn(2) == 1,
		CanaryStepSize:        float64(1+rng.Intn(100)) / 100,
		CanaryStepInterval:    time.Duration(1+rng.Intn(1000)) * time.Millisecond,
		RollingBatchSize:      1 + rng.Intn(100),
	}
}

type snapshotPropertyCall struct {
	phase      string
	deployment *Deployment
	ctx        context.Context
}

type snapshotPropertyActor struct {
	calls   chan snapshotPropertyCall
	release <-chan struct{}
}

func (a *snapshotPropertyActor) Provision(ctx context.Context, d *Deployment) error {
	select {
	case a.calls <- snapshotPropertyCall{phase: "provision", deployment: d, ctx: ctx}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-a.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *snapshotPropertyActor) Activate(ctx context.Context, d *Deployment) error {
	select {
	case a.calls <- snapshotPropertyCall{phase: "activate", deployment: d, ctx: ctx}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *snapshotPropertyActor) Rollback(ctx context.Context, d *Deployment) error {
	select {
	case a.calls <- snapshotPropertyCall{phase: "rollback", deployment: d, ctx: ctx}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
