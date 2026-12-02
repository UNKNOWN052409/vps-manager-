// Package multiagent implements the Multi-Agent Runtime — specialized agents
// for scheduling, networking, storage, healing, security, and optimization
// cooperating under a coordinator.
//
// Each agent has:
//   - A specialization (scheduler, networking, storage, healing, security, optimizer)
//   - A goal it pursues autonomously
//   - Communication channels via the coordinator
//   - A shared world model (the knowledge graph + metrics)
//
// The coordinator mediates between agents, resolves conflicts, and ensures
// the system acts coherently even when agents have competing goals.
package multiagent

import (
	"log/slog"
	"sync"
	"time"
)

// ── Agent ──

// AgentType identifies the specialization of an agent.
type AgentType string

const (
	AgentScheduler  AgentType = "scheduler"
	AgentNetwork    AgentType = "network"
	AgentStorage    AgentType = "storage"
	AgentHealer     AgentType = "healer"
	AgentSecurity   AgentType = "security"
	AgentOptimizer  AgentType = "optimizer"
	AgentAutoscaler AgentType = "autoscaler"
	AgentPredictor  AgentType = "predictor"
)

// Priority defines agent decision urgency.
type Priority int

const (
	PriorityLow      Priority = 0
	PriorityNormal   Priority = 50
	PriorityHigh     Priority = 80
	PriorityCritical Priority = 100
)

// Proposal is a suggested action from an agent.
type Proposal struct {
	ID        string    `json:"id"`
	AgentType AgentType `json:"agent_type"`
	Action    string    `json:"action"` // "scale", "migrate", "quarantine", "repair", etc.
	Target    string    `json:"target"` // node ID or resource
	Priority  Priority  `json:"priority"`
	Reason    string    `json:"reason"`
	Impact    string    `json:"impact"` // description of consequences
	CreatedAt time.Time `json:"created_at"`
}

// Agent is the interface all specialized agents implement.
type Agent interface {
	Type() AgentType
	Name() string
	Tick() []Proposal // called periodically to generate proposals
	Priority() Priority
}

// ── Coordinator ──

// Coordinator mediates between agents, resolves conflicts, and executes decisions.
type Coordinator struct {
	mu         sync.RWMutex
	agents     map[AgentType]Agent
	proposals  []Proposal
	history    []Proposal
	onDecision func(proposal Proposal) bool // returns true if executed
}

// NewCoordinator creates the multi-agent coordinator.
func NewCoordinator() *Coordinator {
	return &Coordinator{
		agents:  make(map[AgentType]Agent),
		history: make([]Proposal, 0, 1000),
	}
}

// RegisterAgent adds an agent to the runtime.
func (c *Coordinator) RegisterAgent(a Agent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.agents[a.Type()] = a
	slog.Info("Registered agent", "name", a.Name(), "type", a.Type())
}

// Tick runs one cycle of the multi-agent system:
// 1. Each agent generates proposals
// 2. Coordinator resolves conflicting proposals
// 3. Executes agreed proposals
func (c *Coordinator) Tick() {
	c.mu.RLock()
	agents := make([]Agent, 0, len(c.agents))
	for _, a := range c.agents {
		agents = append(agents, a)
	}
	c.mu.RUnlock()

	// Collect proposals from all agents
	var allProposals []Proposal
	for _, a := range agents {
		proposals := a.Tick()
		allProposals = append(allProposals, proposals...)
	}

	if len(allProposals) == 0 {
		return
	}

	// Resolve conflicts: for conflicting proposals, keep the highest priority
	resolved := c.resolveConflicts(allProposals)

	// Execute resolved proposals
	for _, prop := range resolved {
		if c.onDecision != nil {
			executed := c.onDecision(prop)
			if executed {
				slog.Info("Executed agent proposal", "agent_type", prop.AgentType, "action", prop.Action, "target", prop.Target)
			}
		}
	}

	// Record for history
	c.mu.Lock()
	c.proposals = allProposals
	c.history = append(c.history, resolved...)
	if len(c.history) > 1000 {
		c.history = c.history[len(c.history)-1000:]
	}
	c.mu.Unlock()
}

// resolveConflicts handles conflicting proposals from different agents.
// Strategy: for actions on the same target, keep the highest priority.
// For exclusive actions (migrate + quarantine on same node), keep the
// more conservative one (quarantine wins over migrate).
func (c *Coordinator) resolveConflicts(proposals []Proposal) []Proposal {
	// Group by target
	byTarget := make(map[string][]Proposal)
	for _, p := range proposals {
		byTarget[p.Target] = append(byTarget[p.Target], p)
	}

	var resolved []Proposal
	for target, props := range byTarget {
		if len(props) == 1 {
			resolved = append(resolved, props[0])
			continue
		}

		// Check for conflicts
		hasQuarantine := false
		hasMigrate := false
		var highestPri Proposal

		for _, p := range props {
			if p.Action == "quarantine" {
				hasQuarantine = true
			}
			if p.Action == "migrate" {
				hasMigrate = true
			}
			if int(p.Priority) > int(highestPri.Priority) {
				highestPri = p
			}
		}

		// Conflict resolution rules
		if hasQuarantine && hasMigrate {
			// Quarantine wins — security overrides optimization
			for _, p := range props {
				if p.Action == "quarantine" {
					resolved = append(resolved, p)
					break
				}
			}
			continue
		}

		// Default: highest priority wins
		_ = target
		resolved = append(resolved, highestPri)
	}

	return resolved
}

// OnDecision registers the decision callback.
func (c *Coordinator) OnDecision(fn func(Proposal) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onDecision = fn
}

// RecentProposals returns proposals from the last tick.
func (c *Coordinator) RecentProposals() []Proposal {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]Proposal, len(c.proposals))
	copy(out, c.proposals)
	return out
}

// History returns the decision history.
func (c *Coordinator) History() []Proposal {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]Proposal, len(c.history))
	copy(out, c.history)
	return out
}

// GetAgent returns an agent by type.
func (c *Coordinator) GetAgent(t AgentType) Agent {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.agents[t]
}

// AgentCount returns the number of registered agents.
func (c *Coordinator) AgentCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.agents)
}

// ── Built-in Agents ──

// BaseAgent provides common agent functionality.
type BaseAgent struct {
	agentType AgentType
	name      string
	priority  Priority
	tickFn    func() []Proposal
}

func (b *BaseAgent) Type() AgentType    { return b.agentType }
func (b *BaseAgent) Name() string       { return b.name }
func (b *BaseAgent) Priority() Priority { return b.priority }
func (b *BaseAgent) Tick() []Proposal {
	if b.tickFn != nil {
		return b.tickFn()
	}
	return nil
}

// NewAgent creates a simple agent with a tick function.
func NewAgent(t AgentType, name string, pri Priority, tickFn func() []Proposal) Agent {
	return &BaseAgent{
		agentType: t,
		name:      name,
		priority:  pri,
		tickFn:    tickFn,
	}
}

// NewDefaultAgents creates a standard set of agents for the runtime.
// Note: agents register but generate no proposals until SetAgentTickFn
// is called by main.go to wire them to real subsystems.
func NewDefaultAgents(coordinator *Coordinator) {
	coordinator.RegisterAgent(NewAgent(AgentScheduler, "scheduler-agent", PriorityHigh, func() []Proposal {
		return nil // wired externally via coordinator.SetAgentTickFn
	}))
	coordinator.RegisterAgent(NewAgent(AgentHealer, "healer-agent", PriorityHigh, func() []Proposal {
		return nil
	}))
	coordinator.RegisterAgent(NewAgent(AgentSecurity, "security-agent", PriorityCritical, func() []Proposal {
		return nil
	}))
	coordinator.RegisterAgent(NewAgent(AgentOptimizer, "optimizer-agent", PriorityNormal, func() []Proposal {
		return nil
	}))
	coordinator.RegisterAgent(NewAgent(AgentAutoscaler, "autoscaler-agent", PriorityNormal, func() []Proposal {
		return nil
	}))
}

// SetAgentTickFn replaces the tick function for a registered agent.
func (c *Coordinator) SetAgentTickFn(t AgentType, fn func() []Proposal) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if a, ok := c.agents[t]; ok {
		if ba, ok := a.(*BaseAgent); ok {
			ba.tickFn = fn
			slog.Info("Tick function set for agent", "name", t)
		}
	}
}
