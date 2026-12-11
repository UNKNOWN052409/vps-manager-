package multiagent

import (
	"testing"
)

type testAgent struct {
	typ       AgentType
	name      string
	priority  Priority
	proposals []Proposal
}

func (a *testAgent) Type() AgentType    { return a.typ }
func (a *testAgent) Name() string       { return a.name }
func (a *testAgent) Tick() []Proposal   { return a.proposals }
func (a *testAgent) Priority() Priority { return a.priority }

func TestCoordinator_RegisterAgent(t *testing.T) {
	c := NewCoordinator()
	a := &testAgent{typ: AgentScheduler, name: "test-sched", priority: PriorityNormal}
	c.RegisterAgent(a)

	if len(c.agents) != 1 {
		t.Fatalf("expected 1 agent, got %d", len(c.agents))
	}
}

func TestCoordinator_TickNoAgents(t *testing.T) {
	c := NewCoordinator()
	c.Tick() // should not panic
}

func TestCoordinator_TickSingleAgent(t *testing.T) {
	c := NewCoordinator()
	executed := false
	c.OnDecision(func(p Proposal) bool { executed = true; return true })

	a := &testAgent{
		typ: AgentScheduler, name: "sched", priority: PriorityHigh,
		proposals: []Proposal{
			{ID: "prop-1", Action: "scale", Target: "node-1", Priority: PriorityNormal, Reason: "high load"},
		},
	}
	c.RegisterAgent(a)
	c.Tick()

	if !executed {
		t.Fatal("expected proposal to be executed")
	}
}

func TestCoordinator_MultipleAgentsDifferentTargets(t *testing.T) {
	c := NewCoordinator()
	executed := 0
	c.OnDecision(func(p Proposal) bool { executed++; return true })

	c.RegisterAgent(&testAgent{
		typ: AgentScheduler, name: "sched", priority: PriorityNormal,
		proposals: []Proposal{
			{ID: "sched-prop", Action: "scale", Target: "node-a", Priority: PriorityNormal},
		},
	})
	c.RegisterAgent(&testAgent{
		typ: AgentHealer, name: "healer", priority: PriorityHigh,
		proposals: []Proposal{
			{ID: "heal-prop", Action: "restart", Target: "node-b", Priority: PriorityHigh},
		},
	})
	c.RegisterAgent(&testAgent{
		typ: AgentSecurity, name: "sec", priority: PriorityCritical,
		proposals: []Proposal{
			{ID: "sec-prop", Action: "quarantine", Target: "node-c", Priority: PriorityCritical},
		},
	})

	c.Tick()

	if executed != 3 {
		t.Fatalf("expected 3 proposals executed, got %d", executed)
	}
}

func TestCoordinator_ConflictQuarantineWins(t *testing.T) {
	c := NewCoordinator()
	c.OnDecision(func(p Proposal) bool { return true })

	c.RegisterAgent(&testAgent{
		typ: AgentOptimizer, name: "opt", priority: PriorityNormal,
		proposals: []Proposal{
			{ID: "migrate-prop", Action: "migrate", Target: "node-1", Priority: PriorityNormal},
		},
	})
	c.RegisterAgent(&testAgent{
		typ: AgentSecurity, name: "sec", priority: PriorityCritical,
		proposals: []Proposal{
			{ID: "quarantine-prop", Action: "quarantine", Target: "node-1", Priority: PriorityCritical},
		},
	})

	c.Tick()

	props := c.RecentProposals()
	quarantineFound := false
	for _, p := range props {
		if p.Action == "quarantine" {
			quarantineFound = true
			break
		}
	}
	if !quarantineFound {
		t.Fatal("expected quarantine to win conflict on same target")
	}
}

func TestCoordinator_HighestPriorityWins(t *testing.T) {
	c := NewCoordinator()
	c.OnDecision(func(p Proposal) bool { return true })

	c.RegisterAgent(&testAgent{
		typ: AgentScheduler, name: "low", priority: PriorityLow,
		proposals: []Proposal{
			{ID: "low-prop", Action: "scale", Target: "node-1", Priority: PriorityLow},
		},
	})
	c.RegisterAgent(&testAgent{
		typ: AgentHealer, name: "high", priority: PriorityHigh,
		proposals: []Proposal{
			{ID: "high-prop", Action: "restart", Target: "node-1", Priority: PriorityHigh},
		},
	})

	c.Tick()

	// History contains resolved proposals after conflict resolution
	hist := c.History()
	if len(hist) == 0 {
		t.Fatal("expected at least one resolved proposal")
	}
	highest := hist[len(hist)-1]
	if highest.Priority != PriorityHigh {
		t.Fatalf("expected high priority to win, got %d", highest.Priority)
	}
	if highest.Action != "restart" {
		t.Fatalf("expected restart action to win, got %s", highest.Action)
	}
}

func TestCoordinator_OnDecisionRejected(t *testing.T) {
	c := NewCoordinator()
	c.OnDecision(func(p Proposal) bool { return false })

	a := &testAgent{
		typ: AgentAutoscaler, name: "as",
		proposals: []Proposal{
			{ID: "rej-prop", Action: "scale", Target: "node-1", Priority: PriorityNormal},
		},
	}
	c.RegisterAgent(a)
	c.Tick()

	// Proposal is still resolved (goes to history) even if rejected by callback
	props := c.RecentProposals()
	if len(props) == 0 {
		t.Fatal("expected proposals in history even if rejected")
	}
}

func TestCoordinator_NoDecisionCallback(t *testing.T) {
	c := NewCoordinator()
	a := &testAgent{
		typ: AgentPredictor, name: "pred",
		proposals: []Proposal{
			{ID: "pred-prop", Action: "predict", Target: "node-1", Priority: PriorityNormal},
		},
	}
	c.RegisterAgent(a)
	c.Tick()

	props := c.RecentProposals()
	if len(props) == 0 {
		t.Fatal("expected proposals even without callback")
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
}

func TestAgentTypes(t *testing.T) {
	types := []AgentType{AgentScheduler, AgentNetwork, AgentStorage, AgentHealer, AgentSecurity, AgentOptimizer, AgentAutoscaler, AgentPredictor}
	for _, at := range types {
		if string(at) == "" {
			t.Fatalf("empty agent type constant")
		}
	}
}
