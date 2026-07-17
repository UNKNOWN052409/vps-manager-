package deploy

import (
	"context"
	"testing"
	"time"
)

func TestNewEngine(t *testing.T) {
	e := NewEngine(nil)
	if e == nil {
		t.Fatal("NewEngine returned nil")
	}
	if e.cfg == nil {
		t.Fatal("config is nil")
	}
	if e.cfg.Strategy != StrategyBlueGreen {
		t.Errorf("expected blue_green strategy, got %s", e.cfg.Strategy)
	}
}

func TestStartBlueGreenDeployment(t *testing.T) {
	e := NewEngine(nil)
	e.cfg.HealthCheckInterval = 10 * time.Millisecond
	e.cfg.MinHealthCheckSamples = 2
	e.HealthCheckFn = func(ctx context.Context, endpoint string) HealthResult {
		return HealthResult{Passed: true}
	}

	d, err := e.StartDeployment("v1.0.0", StrategyBlueGreen)
	if err != nil {
		t.Fatalf("StartDeployment: %v", err)
	}

	if d.ID == "" {
		t.Error("deployment ID is empty")
	}
	if d.Version != "v1.0.0" {
		t.Errorf("expected version v1.0.0, got %s", d.Version)
	}

	// Wait for deployment to complete
	time.Sleep(200 * time.Millisecond)

	// Check by ID
	dep := e.DeploymentByID(d.ID)
	if dep == nil {
		t.Fatal("deployment not found")
	}
	if dep.Status != StatusActive {
		t.Errorf("expected active, got %s", dep.Status)
	}
}

func TestDeploymentHealthCheckFailure(t *testing.T) {
	e := NewEngine(nil)
	e.cfg.HealthCheckInterval = 10 * time.Millisecond
	e.cfg.MinHealthCheckSamples = 2
	e.cfg.RollbackOnFailure = true

	// Always fail health checks
	healthCount := 0
	e.HealthCheckFn = func(ctx context.Context, endpoint string) HealthResult {
		healthCount++
		return HealthResult{Passed: false, Error: "simulated failure"}
	}

	d, err := e.StartDeployment("v1.0.0", StrategyBlueGreen)
	if err != nil {
		t.Fatalf("StartDeployment: %v", err)
	}

	time.Sleep(200 * time.Millisecond)

	dep := e.DeploymentByID(d.ID)
	if dep == nil {
		t.Fatal("deployment not found")
	}
	if dep.Status != StatusFailed && dep.Status != StatusRolledBack {
		t.Errorf("expected failed/rolled_back, got %s", dep.Status)
	}
}

func TestTrafficPredictor(t *testing.T) {
	p := NewTrafficPredictor(10)

	// Record a baseline
	for i := 0; i < 10; i++ {
		p.Record(100.0)
	}

	// At average traffic, score should be ~0.5
	score := p.OptimalDeployScore(100.0)
	if score < 0.3 || score > 0.8 {
		t.Errorf("expected score ~0.5 at average traffic, got %.2f", score)
	}

	// High traffic should give low score
	score = p.OptimalDeployScore(500.0)
	if score > 0.5 {
		t.Errorf("expected low score at high traffic, got %.2f", score)
	}

	// Low traffic should give high score
	score = p.OptimalDeployScore(20.0)
	if score < 0.5 {
		t.Errorf("expected high score at low traffic, got %.2f", score)
	}
}

func TestRecommendDeployWindow(t *testing.T) {
	p := NewTrafficPredictor(10)

	// Establish baseline
	for i := 0; i < 10; i++ {
		p.Record(100.0)
	}

	// At low traffic, should recommend
	if !p.RecommendDeployWindow(30.0) {
		t.Error("expected recommend at low traffic")
	}

	// At high traffic, should NOT recommend
	if p.RecommendDeployWindow(300.0) {
		t.Error("expected NOT recommend at high traffic")
	}
}

func TestListDeployments(t *testing.T) {
	e := NewEngine(nil)
	deployments := e.ListDeployments()
	if len(deployments) != 0 {
		t.Errorf("expected 0 deployments, got %d", len(deployments))
	}
}

func TestMultipleDeployments(t *testing.T) {
	e := NewEngine(nil)
	e.cfg.HealthCheckInterval = 10 * time.Millisecond
	e.cfg.MinHealthCheckSamples = 2
	e.HealthCheckFn = func(ctx context.Context, endpoint string) HealthResult {
		return HealthResult{Passed: true}
	}

	d1, _ := e.StartDeployment("v1.0.0", StrategyBlueGreen)
	time.Sleep(10 * time.Millisecond) // Ensure different timestamps
	d2, _ := e.StartDeployment("v2.0.0", StrategyBlueGreen)

	time.Sleep(200 * time.Millisecond)

	if e.DeploymentByID(d1.ID) == nil {
		t.Errorf("d1 (%s) not found", d1.ID)
	}
	if e.DeploymentByID(d2.ID) == nil {
		t.Errorf("d2 (%s) not found", d2.ID)
	}

	// d2 should be active (most recent)
	status := e.Status()
	if status == nil {
		t.Fatal("no active deployment")
	}
	if status.Version != "v2.0.0" {
		t.Errorf("expected active version v2.0.0, got %s", status.Version)
	}
}

func TestDeploymentStrategyToString(t *testing.T) {
	tests := []struct {
		s    Strategy
		want string
	}{
		{StrategyBlueGreen, "blue_green"},
		{StrategyCanary, "canary"},
		{StrategyRolling, "rolling"},
	}
	for _, tc := range tests {
		if tc.s.String() != tc.want {
			t.Errorf("Strategy(%d).String() = %s, want %s", tc.s, tc.s.String(), tc.want)
		}
	}
}

func TestDeploymentStatusToString(t *testing.T) {
	tests := []struct {
		s    DeploymentStatus
		want string
	}{
		{StatusPending, "pending"},
		{StatusDeploying, "deploying"},
		{StatusTesting, "testing"},
		{StatusActive, "active"},
		{StatusRolledBack, "rolled_back"},
		{StatusFailed, "failed"},
	}
	for _, tc := range tests {
		if tc.s.String() != tc.want {
			t.Errorf("DeploymentStatus(%d).String() = %s, want %s", tc.s, tc.s.String(), tc.want)
		}
	}
}

func TestConcurrentDeployAccess(t *testing.T) {
	e := NewEngine(nil)
	e.HealthCheckFn = func(ctx context.Context, endpoint string) HealthResult {
		return HealthResult{Passed: true}
	}

	done := make(chan bool, 20)
	for i := 0; i < 10; i++ {
		go func(n int) {
			e.StartDeployment("v1.0.0", StrategyBlueGreen)
			done <- true
		}(i)
	}
	for i := 0; i < 10; i++ {
		go func() {
			e.ListDeployments()
			done <- true
		}()
	}
	for i := 0; i < 20; i++ {
		<-done
	}
}
