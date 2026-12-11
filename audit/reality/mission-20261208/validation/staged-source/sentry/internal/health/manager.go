// Package health provides a real health check framework.
package health

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// ManagerImpl implements the Manager interface.
type ManagerImpl struct {
	mu        sync.RWMutex
	checkers  map[string]Checker
	status    Status
	listeners []func(old, new Status)
	startTime time.Time
	stopCh    chan struct{}
	wg        sync.WaitGroup
}

// NewManager creates a health manager.
func NewManager() *ManagerImpl {
	return &ManagerImpl{
		checkers:  make(map[string]Checker),
		status:    StatusUnknown,
		startTime: time.Now(),
	}
}

// Register adds a health checker for a component.
func (m *ManagerImpl) Register(name string, checker Checker) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.checkers[name] = checker
}

// Unregister removes a health checker.
func (m *ManagerImpl) Unregister(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.checkers, name)
}

// Run performs all registered checks.
func (m *ManagerImpl) Run(ctx context.Context) *Report {
	m.mu.RLock()
	names := make([]string, 0, len(m.checkers))
	for name := range m.checkers {
		names = append(names, name)
	}
	m.mu.RUnlock()

	report := &Report{
		CheckedAt: time.Now(),
		Uptime:    time.Since(m.startTime),
	}

	var worst Status = StatusHealthy

	for _, name := range names {
		m.mu.RLock()
		checker := m.checkers[name]
		m.mu.RUnlock()

		ch := m.runCheck(ctx, name, checker)
		report.Checks = append(report.Checks, ch)

		if ch.Status > worst {
			worst = ch.Status
		}
	}

	report.Status = worst

	// Notify on status change
	m.mu.RLock()
	oldStatus := m.status
	m.mu.RUnlock()

	if oldStatus != worst {
		m.mu.Lock()
		m.status = worst
		listeners := make([]func(old, new Status), len(m.listeners))
		copy(listeners, m.listeners)
		m.mu.Unlock()

		for _, fn := range listeners {
			fn(oldStatus, worst)
		}
	}

	return report
}

// RunAsync runs checks asynchronously and returns a channel.
func (m *ManagerImpl) RunAsync(ctx context.Context) <-chan *Report {
	ch := make(chan *Report, 1)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[Health] Panic in RunAsync", "panic", r)
			}
		}()
		ch <- m.Run(ctx)
	}()
	return ch
}

// Status returns the aggregated system status.
func (m *ManagerImpl) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.status
}

// IsHealthy returns true if all checks pass.
func (m *ManagerImpl) IsHealthy() bool {
	return m.Status() == StatusHealthy || m.Status() == StatusUnknown
}

// OnChange registers a callback for health status changes.
func (m *ManagerImpl) OnChange(fn func(old, new Status)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners = append(m.listeners, fn)
}

// Start begins periodic health checking.
func (m *ManagerImpl) Start(ctx context.Context, interval time.Duration) {
	m.stopCh = make(chan struct{})
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[Health] Panic in health monitor", "panic", r)
			}
		}()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		m.Run(ctx)

		for {
			select {
			case <-ticker.C:
				m.Run(ctx)
			case <-m.stopCh:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
}

// Stop stops periodic health checking and waits for goroutine exit.
func (m *ManagerImpl) Stop() {
	if m.stopCh != nil {
		close(m.stopCh)
	}
	m.wg.Wait()
}

// SetStartTime sets the start time for uptime calculation.
func (m *ManagerImpl) SetStartTime(t time.Time) {
	m.startTime = t
}

func (m *ManagerImpl) runCheck(ctx context.Context, name string, checker Checker) Check {
	start := time.Now()
	ch := checker.Health(ctx)
	ch.Name = name
	ch.Duration = time.Since(start)
	ch.CheckedAt = time.Now()

	if ch.Status == StatusUnknown {
		ch.Status = StatusHealthy
	}

	return ch
}
