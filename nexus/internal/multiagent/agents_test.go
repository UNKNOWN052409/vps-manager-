package multiagent

import (
	"testing"
)

// testAgent is a simple agent for testing
type testAgent struct {
	typ      AgentType
	name     string
	priority Priority
	proposals []Proposal
}

func (a *testAgent) Type() AgentType        { return a.typ }
func (a *testAgent) Name() string            { return a.name }
func (a *testAgent) Tick() []Proposal        { return a.proposals }
func (a *testAgent) Priority() Priority      { return a.priority }

func TestCoordinator_RegisterAgent(t *testing.T) {
	c := NewCoordinator()
	a := &testAgent{typ: AgentScheduler, name: "test-sched", priority: PriorityNormal}
	c.RegisterAgent(a)

	if len(c.agents) != 1 {
		t.Fatalf("expected 1 agent, got %d", len(c.agents))
	}
	if c.agents[AgentScheduler] == nil {
		t.Fatal("expected scheduler agent to be registered")
	}
}

func TestCoordinator_TickNoAgents(t *testing.T) {
	c := NewCoordinator()
	c.Tick() // should not panic
}

func TestCoordinator_TickSingleAgent(t *testing.T) {
	c := NewCoordinator()
	c.OnDecision(func(p Proposal) bool { return true })

	a := &testAgent{
		typ:      AgentScheduler,
		name:     "sched",
		priority: PriorityHigh,
		proposals: []Proposal{
			{ID: "prop-1", Action: "scale", Target: "node-1", Priority: PriorityNormal, Reason: "high load"},
		},
	}
	c.RegisterAgent(a)
	c.Tick()

	c.mu.RLock()
	historyLen := len(c.history)
	c.mu.RUnlock()

	if historyLen != 1 {
		t.Fatalf("expected 1 proposal in history, got %d", historyLen)
	}
}

func TestCoordinator_MultipleAgents(t *testing.T) {
	c := NewCoordinator()
	c.OnDecision(func(p Proposal) bool { return true })

	agents := []Agent{
		&testAgent{typ: AgentScheduler, name: "sched", priority: PriorityNormal, proposals: []Proposal{
			{ID: "sched-prop", Action: "scale", Priority: PriorityNormal},
		}},
		&testAgent{typ: AgentHealer, name: "healer", priority: PriorityHigh, proposals: []Proposal{
			{ID: "heal-prop", Action: "restart", Priority: PriorityHigh},
		}},
		&testAgent{typ: AgentSecurity, name: "sec", priority: PriorityCritical, proposals: []Proposal{
			{ID: "sec-prop", Action: "quarantine", Priority: PriorityCritical},
		}},
	}

	for _, a := range agents {
		c.RegisterAgent(a)
	}

	c.Tick()

	c.mu.RLock()
	historyLen := len(c.history)
	c.mu.RUnlock()

	if historyLen != 3 {
		t.Fatalf("expected 3 proposals, got %d", historyLen)
	}
}

func TestCoordinator_OnDecision(t *testing.T) {
	c := NewCoordinator()
	executed := false
	c.OnDecision(func(p Proposal) bool {
		executed = true
		return true
	})

	a := &testAgent{
		typ:      AgentOptimizer,
		name:     "opt",
		proposals: []Proposal{
			{ID: "opt-prop", Action: "rebalance", Priority: PriorityNormal},
		},
	}
	c.RegisterAgent(a)
	c.Tick()

	if !executed {
		t.Fatal("expected OnDecision callback to be invoked")
	}
}

func TestCoordinator_OnDecisionRejected(t *testing.T) {
	c := NewCoordinator()
	c.OnDecision(func(p Proposal) bool { return false })

	a := &testAgent{
		typ: AgentAutoscaler,
		name: "autoscaler",
		proposals: []Proposal{
			{ID: "rejected-prop", Action: "scale", Priority: PriorityNormal},
		},
	}
	c.RegisterAgent(a)
	c.Tick()

	c.mu.RLock()
	historyLen := len(c.history)
	c.mu.RUnlock()

	if historyLen != 0 {
		t.Fatalf("expected rejected proposal to not be in history, got %d", historyLen)
	}
}

func TestCoordinator_NoDecisionCallback(t *testing.T) {
	c := NewCoordinator()
	// Should not panic when OnDecision is nil
	a := &testAgent{
		typ: AgentPredictor,
		name: "pred",
		proposals: []Proposal{
			{ID: "pred-prop", Action: "predict", Priority: PriorityNormal},
		},
	}
	c.RegisterAgent(a)
	c.Tick()

	c.mu.RLock()
	historyLen := len(c.history)
	c.mu.RUnlock()

	if historyLen != 0 {
		t.Fatalf("expected 0 proposals without callback, got %d", historyLen)
	}
}

func TestProposalPriorities(t *testing.T) {
	if PriorityLow != 0 {
		t.Fatalf("expected PriorityLow=0, got %d", PriorityLow)
	}
	if PriorityNormal != 50 {
		t.Fatalf("expected PriorityNormal=50, got %d", PriorityNormal)
	}
	if PriorityHigh != 80 {
		t.Fatalf("expected PriorityHigh=80, got %d", PriorityHigh)
	}
	if PriorityCritical != 100 {
		t.Fatalf("expected PriorityCritical=100, got %d", PriorityCritical)
	}
}

func TestAgentTypes(t *testing.T) {
	types := []AgentType{AgentScheduler, AgentNetwork, AgentStorage, AgentHealer, AgentSecurity, AgentOptimizer, AgentAutoscaler, AgentPredictor}
	for _, at := range types {
		if string(at) == "" {
			t.Fatalf("empty agent type constant")
		}
	}
}
