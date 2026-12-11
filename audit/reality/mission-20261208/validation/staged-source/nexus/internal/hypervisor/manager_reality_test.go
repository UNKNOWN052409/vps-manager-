package hypervisor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// This fixture verifies manager ownership. It does not emulate a real cloud.
type managerProvider struct {
	name     string
	instance *Instance
	err      error
	mu       sync.Mutex
	destroys int
	execs    int
	entered  chan struct{}
	release  chan struct{}
}

func (p *managerProvider) Name() string { return p.name }
func (p *managerProvider) Provision(context.Context, ProvisionRequest) (*Instance, error) {
	return p.instance, p.err
}
func (p *managerProvider) Destroy(context.Context, string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.destroys++
	return p.err
}
func (p *managerProvider) GetStatus(context.Context, string) (string, error) { return "running", nil }
func (p *managerProvider) GetMetrics(context.Context, string) (map[string]float64, error) {
	return nil, nil
}
func (p *managerProvider) Exec(ctx context.Context, id, command string) (string, error) {
	p.mu.Lock()
	p.execs++
	p.mu.Unlock()
	if p.entered != nil {
		close(p.entered)
		select {
		case <-p.release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return p.name + ":" + id, nil
}

func TestRealityManagerSnapshotsAndProviderBinding(t *testing.T) {
	h := NewHypervisor()
	p := &managerProvider{name: "owned", instance: &Instance{ID: "one", Provider: "owned", Tags: map[string]string{"owner": "original"}}}
	h.RegisterProvider(p)
	inst, err := h.Provision(context.Background(), ProvisionRequest{Provider: "owned"})
	if err != nil {
		t.Fatal(err)
	}
	inst.ID, inst.Provider, inst.Tags["owner"] = "other", "local", "caller"
	p.instance.Tags["owner"] = "provider"
	listed := h.ListInstances()
	if len(listed) != 1 || listed[0].ID != "one" || listed[0].Provider != "owned" || listed[0].Tags["owner"] != "original" {
		t.Fatalf("managed identity escaped: %+v", listed)
	}
	listed[0].ID, listed[0].Provider, listed[0].Tags["owner"] = "third", "local", "listed"
	replacement := &managerProvider{name: "owned"}
	h.RegisterProvider(replacement)
	output, err := h.Exec(context.Background(), "one", "ignored")
	if err != nil || output != "owned:one" || p.execs != 1 || replacement.execs != 0 {
		t.Fatalf("provider binding changed: output=%q error=%v original=%d replacement=%d", output, err, p.execs, replacement.execs)
	}
	if err := h.Destroy(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	if p.destroys != 1 || replacement.destroys != 0 {
		t.Fatal("destroy redirected to replacement provider")
	}
}

func TestRealityManagerRejectsUnknownOrInvalidIdentity(t *testing.T) {
	h := NewHypervisor()
	if _, err := h.Provision(context.Background(), ProvisionRequest{Provider: "missing"}); err == nil {
		t.Fatal("unknown explicit provider silently selected another provider")
	}
	for _, inst := range []*Instance{nil, {Provider: "invalid"}, {ID: "one", Provider: "other"}} {
		p := &managerProvider{name: "invalid", instance: inst}
		h.RegisterProvider(p)
		if _, err := h.Provision(context.Background(), ProvisionRequest{Provider: "invalid"}); err == nil {
			t.Fatalf("accepted invalid provider response: %+v", inst)
		}
	}
	if len(h.ListInstances()) != 0 {
		t.Fatal("invalid result registered an instance")
	}
}

func TestRealityManagerConcurrentDestroyHasOneEffect(t *testing.T) {
	h := NewHypervisor()
	p := &managerProvider{name: "owned", instance: &Instance{ID: "one", Provider: "owned"}}
	h.RegisterProvider(p)
	if _, err := h.Provision(context.Background(), ProvisionRequest{Provider: "owned"}); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 64 {
		group.Add(1)
		go func() { defer group.Done(); _ = h.Destroy(context.Background(), "one") }()
	}
	group.Wait()
	if p.destroys != 1 || len(h.ListInstances()) != 0 {
		t.Fatalf("destroy effects=%d", p.destroys)
	}
}

func TestRealityManagerWaitingOperationHonorsContext(t *testing.T) {
	h := NewHypervisor()
	p := &managerProvider{name: "owned", instance: &Instance{ID: "one", Provider: "owned"}, entered: make(chan struct{}), release: make(chan struct{})}
	h.RegisterProvider(p)
	if _, err := h.Provision(context.Background(), ProvisionRequest{Provider: "owned"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _, _ = h.Exec(context.Background(), "one", "blocking") }()
	<-p.entered
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := h.Destroy(ctx, "one"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting operation ignored deadline: %v", err)
	}
	close(p.release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("execution did not finish")
	}
	if p.destroys != 0 {
		t.Fatal("timed-out operation reached provider")
	}
}

func TestRealityManagerProviderSelectionConcurrentWithRegistration(t *testing.T) {
	h := NewHypervisor()
	var group sync.WaitGroup
	group.Add(2)
	go func() {
		defer group.Done()
		for i := range 100 {
			h.RegisterProvider(&managerProvider{name: fmt.Sprintf("provider-%d", i)})
		}
	}()
	go func() {
		defer group.Done()
		for range 100 {
			inst, err := h.Provision(context.Background(), ProvisionRequest{})
			if inst != nil && err == nil && inst.Provider != "local" {
				t.Error("empty provider request did not select local")
			}
		}
	}()
	group.Wait()
}

func TestRealityManagerDuplicateIdentityAndFailedDestroyPreserveOwner(t *testing.T) {
	h := NewHypervisor()
	p := &managerProvider{name: "owned", instance: &Instance{ID: "one", Provider: "owned"}}
	h.RegisterProvider(p)
	if _, err := h.Provision(context.Background(), ProvisionRequest{Provider: "owned"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Provision(context.Background(), ProvisionRequest{Provider: "owned"}); err == nil {
		t.Fatal("duplicate identity replaced existing owner")
	}
	p.err = errors.New("provider unavailable")
	if err := h.Destroy(context.Background(), "one"); err == nil {
		t.Fatal("provider failure reported success")
	}
	if len(h.ListInstances()) != 1 {
		t.Fatal("failed destroy lost managed ownership")
	}
}
