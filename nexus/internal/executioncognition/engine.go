// Package executioncognition implements the Execution Cognition Engine.
//
// Mission: Convert user intent into globally optimal execution.
//
// This is not an AI system. It is a deterministic compilation pipeline:
//
//	Intent → ∫(Intent Compiler) → Execution Graph (DAG)
//	                                      ↓
//	                           ∫(Capability Reasoner) → Scored Candidates
//	                                      ↓
//	                           ∫(Execution Planner) → Optimized Schedule
//	                                      ↓
//	                           ∫(Checkpoint Engine) → Failure-Prediction Points
//	                                      ↓
//	                           Final Execution Plan → Kernel → Cells
//
// Every execution contributes back to the Knowledge Fabric and Execution
// Genome, continuously improving future compilations.
package executioncognition

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/capability"
	"github.com/omega-vps/nexus/internal/cognitive"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/optimizer"
)

// ── Pillar Identity ──

const (
	PillarName      = "execution_cognition_engine"
	ComponentName   = "execution-cognition"
	CompilerVersion = 2
	ProtocolVersion = 1
)

// ── Intent Categories ──

type IntentCategory string

const (
	CategoryRun      IntentCategory = "run"      // run a command/model
	CategoryTrain    IntentCategory = "train"    // train a model
	CategoryDeploy   IntentCategory = "deploy"   // deploy a service
	CategoryDownload IntentCategory = "download" // download a file
	CategoryBuild    IntentCategory = "build"    // build an artifact
	CategoryServe    IntentCategory = "serve"    // serve a workload
	CategoryBackup   IntentCategory = "backup"   // backup data
	CategoryUnknown  IntentCategory = "unknown"
)

// ── Execution DAG ──

// ExecutionNode represents one step in the execution DAG.
type ExecutionNode struct {
	ID           string            `json:"id"`
	Action       string            `json:"action"` // "provision", "execute", "transfer", "checkpoint", "verify", "cleanup"
	Label        string            `json:"label"`  // human-readable description
	Category     IntentCategory    `json:"category"`
	Requirements *ResourceReqs     `json:"requirements,omitempty"`
	Dependencies []string          `json:"dependencies"` // IDs of nodes that must complete first
	Timeout      time.Duration     `json:"timeout"`
	Retries      int               `json:"retries"`
	Checkpoint   bool              `json:"checkpoint"` // whether to checkpoint after this step
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// ResourceReqs describes what a single execution step needs.
type ResourceReqs struct {
	MinCPUCores   int     `json:"min_cpu_cores"`
	MinRAMGB      float64 `json:"min_ram_gb"`
	RequiresGPU   bool    `json:"requires_gpu"`
	MinVRAMGB     float64 `json:"min_vram_gb,omitempty"`
	GPUModel      string  `json:"gpu_model,omitempty"`
	MinDiskGB     uint64  `json:"min_disk_gb,omitempty"`
	PreferRegion  string  `json:"prefer_region,omitempty"`
	MaxLatencyMs  float64 `json:"max_latency_ms,omitempty"`
	BandwidthMbps float64 `json:"bandwidth_mbps,omitempty"`
}

// ExecutionGraph is a compiled DAG of execution steps.
type ExecutionGraph struct {
	IntentID  string           `json:"intent_id"`
	Label     string           `json:"label"`
	Category  IntentCategory   `json:"category"`
	Nodes     []*ExecutionNode `json:"nodes"`
	CreatedAt time.Time        `json:"created_at"`
	Version   int              `json:"version"`
}

// ── Capability Match ──

// CellMatch scores how well a Cell matches an execution node's requirements.
type CellMatch struct {
	CellID     string   `json:"cell_id"`
	NodeID     string   `json:"node_id"`
	Score      float64  `json:"score"`      // 0.0-1.0
	Confidence float64  `json:"confidence"` // 0.0-1.0
	Reasons    []string `json:"reasons"`
	Risks      []string `json:"risks"`
}

// ── Execution Plan ──

// AssignedStep is an execution node assigned to a specific Cell.
type AssignedStep struct {
	NodeID        string        `json:"node_id"`
	CellID        string        `json:"cell_id"`
	Action        string        `json:"action"`
	Sequence      int           `json:"sequence"` // global execution order (topological sort)
	EstimatedCost float64       `json:"estimated_cost"`
	EstimatedTime time.Duration `json:"estimated_time"`
	Checkpoint    bool          `json:"checkpoint"`
}

// ExecutionPlan is the final optimized plan ready for execution.
type ExecutionPlan struct {
	IntentID    string         `json:"intent_id"`
	Label       string         `json:"label"`
	Category    IntentCategory `json:"category"`
	Steps       []AssignedStep `json:"steps"`
	TotalCost   float64        `json:"total_cost"`
	TotalTime   time.Duration  `json:"total_time"`
	Checkpoints int            `json:"checkpoints"` // how many checkpoints inserted
	Parallelism int            `json:"parallelism"` // max parallel steps
	Version     int            `json:"version"`
	CompiledAt  time.Time      `json:"compiled_at"`
}

// ── Execution Cognition Engine ──

// Engine is the main Execution Cognition Engine.
// It compiles intent → graph → plan using deterministic, passive intelligence.
type Engine struct {
	mu              sync.RWMutex
	graphs          map[string]*ExecutionGraph
	plans           map[string]*ExecutionPlan
	genome          *ExecutionGenome
	capabilityGraph CapabilitySource
	scheduler       *cognitive.Scheduler
	compilerVersion int

	// Statistics
	totalIntents     int
	totalPlans       int
	totalCheckpoints int
	totalFailures    int
	avgCompileTime   time.Duration
	lastCompileTime  time.Time
}

// CapabilitySource is the interface for querying cell capabilities.
type CapabilitySource interface {
	ListNodes() []*fleet.Node
	GetNode(id string) *fleet.Node
	GetReservoir() fleet.Reservoir
}

// NewCreates a new Execution Cognition Engine.
func New(capSource CapabilitySource, sched *cognitive.Scheduler) *Engine {
	return &Engine{
		graphs:          make(map[string]*ExecutionGraph),
		plans:           make(map[string]*ExecutionPlan),
		genome:          NewExecutionGenome(),
		capabilityGraph: capSource,
		scheduler:       sched,
		compilerVersion: CompilerVersion,
	}
}

// ── Intent Compilation ──

// CompileIntent takes a raw intent (goal + payload) and compiles it into an
// Execution Graph (DAG of steps). This is the primary entry point.
func (e *Engine) CompileIntent(intentID, label, goal, payload string, requirements *ResourceReqs) (*ExecutionGraph, error) {
	start := time.Now()
	cat := classifyIntent(goal, payload)

	graph := &ExecutionGraph{
		IntentID:  intentID,
		Label:     label,
		Category:  cat,
		CreatedAt: time.Now(),
		Version:   e.compilerVersion,
	}

	// Step 1: Parse goal into action nodes
	nodes, err := e.parseGoal(cat, goal, payload, requirements)
	if err != nil {
		e.mu.Lock()
		e.totalFailures++
		e.mu.Unlock()
		return nil, fmt.Errorf("parse goal: %w", err)
	}
	graph.Nodes = nodes

	// Step 2: Add dependency edges based on data flow and resource chaining
	e.resolveDependencies(graph)

	// Step 3: Insert checkpoint nodes based on historical failure patterns
	e.insertCheckpoints(graph)

	// Step 4: Validate the graph (no cycles, all deps resolvable)
	if err := e.validateGraph(graph); err != nil {
		e.mu.Lock()
		e.totalFailures++
		e.mu.Unlock()
		return nil, fmt.Errorf("graph validation: %w", err)
	}

	e.mu.Lock()
	e.graphs[intentID] = graph
	e.totalIntents++
	e.avgCompileTime = (e.avgCompileTime*time.Duration(e.totalIntents-1) + time.Since(start)) / time.Duration(e.totalIntents)
	e.lastCompileTime = time.Now()
	e.mu.Unlock()

	slog.Info("Compiled intent", "intent", intentID, "category", cat, "nodes", len(nodes), "duration", time.Since(start))
	return graph, nil
}

// classifyIntent determines the category of an intent from its goal and payload.
func classifyIntent(goal, payload string) IntentCategory {
	g := strings.ToLower(goal)
	p := strings.ToLower(payload)

	switch {
	case strings.Contains(g, "train") || strings.Contains(g, "model") && strings.Contains(g, "fit"):
		return CategoryTrain
	case strings.Contains(g, "deploy") || strings.Contains(g, "publish"):
		return CategoryDeploy
	case strings.Contains(g, "build") || strings.Contains(g, "compile"):
		return CategoryBuild
	case strings.Contains(g, "download") || strings.Contains(g, "fetch") || strings.Contains(g, "turbo"):
		return CategoryDownload
	case strings.Contains(g, "backup") || strings.Contains(g, "snapshot"):
		return CategoryBackup
	case strings.Contains(g, "serve") || strings.Contains(g, "api") || strings.Contains(p, "server"):
		return CategoryServe
	case strings.Contains(g, "run") || strings.Contains(g, "exec") || strings.Contains(g, "execute"):
		return CategoryRun
	default:
		return CategoryRun
	}
}

// parseGoal decomposes a goal/payload pair into execution nodes.
func (e *Engine) parseGoal(cat IntentCategory, goal, payload string, reqs *ResourceReqs) ([]*ExecutionNode, error) {
	var nodes []*ExecutionNode

	// Every execution starts with a provision step (find available Cells)
	provisionID := fmt.Sprintf("p-%x", time.Now().UnixNano())
	nodes = append(nodes, &ExecutionNode{
		ID:           provisionID,
		Action:       "provision",
		Label:        fmt.Sprintf("Provision resources for %s", goal),
		Category:     cat,
		Requirements: reqs,
		Dependencies: nil,
		Timeout:      5 * time.Minute,
		Retries:      3,
		Checkpoint:   true,
	})

	// Execute step
	execID := fmt.Sprintf("x-%x", time.Now().UnixNano()+1)
	execNode := &ExecutionNode{
		ID:           execID,
		Action:       "execute",
		Label:        fmt.Sprintf("Execute: %s", truncate(goal, 80)),
		Category:     cat,
		Requirements: reqs,
		Dependencies: []string{provisionID},
		Timeout:      30 * time.Minute,
		Retries:      2,
		Checkpoint:   true,
		Metadata: map[string]string{
			"goal":    goal,
			"payload": payload,
		},
	}
	nodes = append(nodes, execNode)

	// Verify step (always validate execution outcome)
	verifyID := fmt.Sprintf("v-%x", time.Now().UnixNano()+2)
	nodes = append(nodes, &ExecutionNode{
		ID:           verifyID,
		Action:       "verify",
		Label:        "Verify execution outcome",
		Category:     cat,
		Requirements: nil, // verification runs on any available Cell
		Dependencies: []string{execID},
		Timeout:      1 * time.Minute,
		Retries:      2,
		Checkpoint:   false,
	})

	// Cleanup step
	cleanupID := fmt.Sprintf("c-%x", time.Now().UnixNano()+3)
	nodes = append(nodes, &ExecutionNode{
		ID:           cleanupID,
		Action:       "cleanup",
		Label:        "Release resources and cleanup",
		Category:     cat,
		Requirements: nil,
		Dependencies: []string{verifyID},
		Timeout:      1 * time.Minute,
		Retries:      1,
		Checkpoint:   false,
	})

	return nodes, nil
}

// resolveDependencies adds data-flow and resource dependencies between nodes.
func (e *Engine) resolveDependencies(g *ExecutionGraph) {
	// Group nodes by action type for dependency analysis
	var execNodes, provisionNodes []*ExecutionNode
	for _, n := range g.Nodes {
		switch n.Action {
		case "execute":
			execNodes = append(execNodes, n)
		case "provision":
			provisionNodes = append(provisionNodes, n)
		}
	}
	_ = execNodes
	_ = provisionNodes
	// Current implementation keeps producer→consumer chains.
	// Future: add data-flow dependencies based on payload analysis.
}

// insertCheckpoints adds checkpoint nodes at intervals and at high-risk steps
// based on historical execution data from the Genome.
func (e *Engine) insertCheckpoints(g *ExecutionGraph) {
	for i, node := range g.Nodes {
		// If Genome suggests this action type is failure-prone, add checkpoint
		if e.genome != nil && e.genome.ShouldCheckpoint(node.Action, node.Category) {
			g.Nodes[i].Checkpoint = true
		}
		// Checkpoint every 3 steps for long sequences
		if i > 0 && i%3 == 0 && node.Action != "cleanup" {
			g.Nodes[i].Checkpoint = true
		}
	}
}

// validateGraph ensures the DAG is acyclic and all deps are satisfiable.
func (e *Engine) validateGraph(g *ExecutionGraph) error {
	if g == nil {
		return fmt.Errorf("execution graph is nil")
	}
	for _, node := range g.Nodes {
		if node == nil || node.ID == "" {
			return fmt.Errorf("execution graph has missing node identity")
		}
	}
	ids := make(map[string]bool, len(g.Nodes))
	for _, n := range g.Nodes {
		if ids[n.ID] {
			return fmt.Errorf("duplicate node ID: %s", n.ID)
		}
		ids[n.ID] = true
		// Ensure all dependencies reference existing nodes
		for _, dep := range n.Dependencies {
			if !ids[dep] && dep != n.ID {
				// dep might be in an earlier node, check all
				found := false
				for _, n2 := range g.Nodes {
					if n2.ID == dep {
						found = true
						break
					}
				}
				if !found {
					return fmt.Errorf("node %s depends on missing node %s", n.ID, dep)
				}
			}
		}
	}

	// Cycle detection via topological sort
	inDegree := make(map[string]int)
	for _, n := range g.Nodes {
		if _, ok := inDegree[n.ID]; !ok {
			inDegree[n.ID] = 0
		}
		for _, dep := range n.Dependencies {
			if dep != n.ID {
				inDegree[n.ID]++
			}
		}
	}

	queue := make([]string, 0)
	for id, deg := range inDegree {
		if deg == 0 {
			queue = append(queue, id)
		}
	}
	visited := 0
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		visited++
		for _, n := range g.Nodes {
			for _, dep := range n.Dependencies {
				if dep == current {
					inDegree[n.ID]--
					if inDegree[n.ID] == 0 {
						queue = append(queue, n.ID)
					}
				}
			}
		}
	}

	if visited != len(g.Nodes) {
		return fmt.Errorf("execution graph contains a cycle (%d/%d nodes visited)", visited, len(g.Nodes))
	}
	return nil
}

// ── Capability Reasoning ──

// ReasonCapabilities matches each execution node against available Cells.
// Returns a []CellMatch per node, sorted by score descending.
func (e *Engine) ReasonCapabilities(graph *ExecutionGraph) (map[string][]CellMatch, error) {
	if graph == nil {
		return nil, fmt.Errorf("execution graph is nil")
	}
	if e.capabilityGraph == nil {
		return nil, fmt.Errorf("capability source not available")
	}

	cells := e.capabilityGraph.ListNodes()
	if len(cells) == 0 {
		return nil, fmt.Errorf("no Cells available for execution")
	}

	matches := make(map[string][]CellMatch)
	for _, node := range graph.Nodes {
		if node.Requirements == nil {
			// No special requirements — any cell works
			var all []CellMatch
			for _, cell := range cells {
				if checkCellRequirements(cell, nil, time.Now()) == nil {
					all = append(all, CellMatch{
						CellID:     cell.ID,
						NodeID:     node.ID,
						Score:      0.5,
						Confidence: 1.0,
						Reasons:    []string{"No special requirements"},
					})
				}
			}
			matches[node.ID] = all
			continue
		}

		var nodeMatches []CellMatch
		reqs := node.Requirements

		for _, cell := range cells {
			if cell == nil || cell.Status != fleet.StatusAlive {
				continue
			}
			score, reasons, risks := e.scoreCellForReqs(cell, reqs)
			if score > 0 {
				nodeMatches = append(nodeMatches, CellMatch{
					CellID:     cell.ID,
					NodeID:     node.ID,
					Score:      score,
					Confidence: 1.0 - float64(len(risks))*0.1,
					Reasons:    reasons,
					Risks:      risks,
				})
			}
		}

		// Sort descending by score
		sort.Slice(nodeMatches, func(i, j int) bool {
			return nodeMatches[i].Score > nodeMatches[j].Score
		})
		matches[node.ID] = nodeMatches
	}

	return matches, nil
}

// scoreCellForReqs scores a single cell against resource requirements.
// checkCellRequirements is a veto, independent of ranking or provider history.
func checkCellRequirements(cell *fleet.Node, reqs *ResourceReqs, now time.Time) error {
	if cell == nil || cell.Status != fleet.StatusAlive || !capability.ObservationFresh(cell.LastSeen, now) {
		return fmt.Errorf("Cell is absent, inactive, or its liveness observation expired")
	}
	if reqs == nil {
		return nil
	}
	for _, value := range []float64{float64(reqs.MinCPUCores), reqs.MinRAMGB, reqs.MinVRAMGB, reqs.MaxLatencyMs, reqs.BandwidthMbps} {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return fmt.Errorf("resource requirement must be finite and nonnegative")
		}
	}
	if err := capability.CheckResourceRequirements(cell.Offering.Capacity, float64(reqs.MinCPUCores), reqs.MinRAMGB, now); err != nil {
		return err
	}
	if reqs.RequiresGPU || reqs.MinVRAMGB > 0 || reqs.GPUModel != "" {
		if (cell.Offering.Type != fleet.OfferingGPU && cell.Offering.Type != fleet.OfferingFull) || cell.Offering.GPUs <= 0 {
			return fmt.Errorf("positive GPU requirement has no offered GPU")
		}
		if math.IsNaN(cell.Offering.VRAMGB) || math.IsInf(cell.Offering.VRAMGB, 0) || cell.Offering.VRAMGB < reqs.MinVRAMGB {
			return fmt.Errorf("VRAM unknown or below positive minimum")
		}
		if reqs.GPUModel != "" && !strings.EqualFold(reqs.GPUModel, cell.Offering.GPUModel) {
			return fmt.Errorf("required GPU model unavailable")
		}
	}
	if reqs.MinDiskGB > 0 && (!cell.MetricAvailable("disk", now) || cell.DiskFree/1024 < reqs.MinDiskGB) {
		return fmt.Errorf("disk headroom unknown or below positive minimum")
	}
	return nil
}

func (e *Engine) scoreCellForReqs(cell *fleet.Node, reqs *ResourceReqs) (float64, []string, []string) {
	now := time.Now()
	if err := checkCellRequirements(cell, reqs, now); err != nil {
		return 0, nil, []string{err.Error()}
	}
	if reqs == nil {
		return .5, []string{"No special requirements"}, nil
	}
	score := 1.0
	var reasons, risks []string
	// Host CPU is a percentage; host RAM is used/total MiB. Neither is capacity.
	if reqs.MinCPUCores > 0 && cell.MetricAvailable("cpu", now) && cell.CPUUsage > 80 {
		risks = append(risks, fmt.Sprintf("CPU pressure high (%.0f%% used)", cell.CPUUsage))
		score -= .3
	}
	if reqs.MinRAMGB > 0 && cell.MetricAvailable("ram", now) && cell.RAMUsage/cell.RAMTotal > .85 {
		risks = append(risks, "High RAM pressure")
		score -= .3
	}
	if reqs.RequiresGPU || reqs.MinVRAMGB > 0 || reqs.GPUModel != "" {
		reasons = append(reasons, fmt.Sprintf("GPU available: %s", cell.Offering.GPUModel))
		if reqs.MinVRAMGB > 0 {
			reasons = append(reasons, fmt.Sprintf("VRAM sufficient: %.0fGB >= %.0fGB", cell.Offering.VRAMGB, reqs.MinVRAMGB))
		}
	}
	if reqs.BandwidthMbps > 0 {
		risks = append(risks, "Bandwidth throughput unknown; offered GB is not a rate")
	}
	if e.genome != nil {
		rel := e.genome.ProviderReliability(cell.Offering.Type)
		if !math.IsNaN(rel) && !math.IsInf(rel, 0) && rel > 0 && rel <= 1 {
			score = score*.7 + rel*.3
			if rel < .3 {
				risks = append(risks, fmt.Sprintf("Low provider reliability: %.0f%%", rel*100))
			}
		}
	}
	return clamp(score, 0, 1), reasons, risks
}

// ── Execution Planning ──

// PlanExecution takes a compiled graph and capability matches, and produces
// an optimized execution plan with topological ordering and Cell assignments.
func (e *Engine) PlanExecution(graph *ExecutionGraph, matches map[string][]CellMatch) (*ExecutionPlan, error) {
	if graph == nil {
		return nil, fmt.Errorf("execution graph is nil")
	}
	if err := e.validateGraph(graph); err != nil {
		return nil, err
	}
	start := time.Now()

	// Topological sort of nodes
	sorted := e.topologicalSort(graph)
	if sorted == nil {
		return nil, fmt.Errorf("cannot plan: graph has cycles")
	}

	// Assign each node to the best matching Cell
	var steps []AssignedStep
	assignments := make(map[string]string) // nodeID → cellID

	for seq, node := range sorted {
		cellMatches := matches[node.ID]
		// Matches belong to this step only; another step cannot relax its minima.
		bestCell := ""
		bestScore := 0.0
		for _, m := range cellMatches {
			if m.NodeID != node.ID || m.CellID == "" || math.IsNaN(m.Score) || math.IsInf(m.Score, 0) || m.Score <= 0 || m.Score > 1 || e.capabilityGraph == nil {
				continue
			}
			// Re-read the current snapshot at assignment time, not just reasoning time.
			current := e.capabilityGraph.GetNode(m.CellID)
			if err := checkCellRequirements(current, node.Requirements, time.Now()); err != nil {
				continue
			}
			if m.Score > bestScore {
				bestScore = m.Score
				bestCell = m.CellID
			}
		}
		if bestCell == "" && (node.Action != "" || node.Requirements != nil) {
			return nil, fmt.Errorf("no hard-eligible Cell for step %s; resource fallback forbidden", node.ID)
		}

		step := AssignedStep{
			NodeID:        node.ID,
			CellID:        bestCell,
			Action:        node.Action,
			Sequence:      seq + 1,
			EstimatedCost: estimateStepCost(node, bestScore),
			EstimatedTime: estimateStepTime(node),
			Checkpoint:    node.Checkpoint,
		}
		steps = append(steps, step)
		assignments[node.ID] = bestCell
	}

	// Calculate parallelism from topological layers
	parallelism := e.calculateParallelism(sorted)

	plan := &ExecutionPlan{
		IntentID:    graph.IntentID,
		Label:       graph.Label,
		Category:    graph.Category,
		Steps:       steps,
		TotalCost:   sumCost(steps),
		TotalTime:   estimateTotalTime(steps),
		Checkpoints: countCheckpoints(steps),
		Parallelism: parallelism,
		Version:     graph.Version,
		CompiledAt:  time.Now(),
	}

	e.mu.Lock()
	e.plans[graph.IntentID] = plan
	e.totalPlans++
	e.mu.Unlock()

	slog.Info("Planned execution", "intent", plan.IntentID, "steps", len(plan.Steps), "checkpoints", float64(plan.Checkpoints), "cost", plan.TotalCost, "parallelism", plan.Parallelism, "elapsed", time.Since(start))

	return plan, nil
}

// topologicalSort produces a topological ordering of the execution graph.
func (e *Engine) topologicalSort(graph *ExecutionGraph) []*ExecutionNode {
	inDegree := make(map[string]int)
	nodeMap := make(map[string]*ExecutionNode)
	for _, n := range graph.Nodes {
		nodeMap[n.ID] = n
		if _, ok := inDegree[n.ID]; !ok {
			inDegree[n.ID] = 0
		}
		for _, dep := range n.Dependencies {
			if dep != n.ID {
				inDegree[n.ID]++
			}
		}
	}

	queue := make([]*ExecutionNode, 0)
	for _, n := range graph.Nodes {
		if inDegree[n.ID] == 0 {
			queue = append(queue, n)
		}
	}

	var sorted []*ExecutionNode
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		sorted = append(sorted, current)
		for _, n := range graph.Nodes {
			for _, dep := range n.Dependencies {
				if dep == current.ID {
					inDegree[n.ID]--
					if inDegree[n.ID] == 0 {
						queue = append(queue, n)
					}
				}
			}
		}
	}

	if len(sorted) != len(graph.Nodes) {
		return nil
	}
	return sorted
}

// calculateParallelism finds the maximum number of nodes that can run concurrently.
func (e *Engine) calculateParallelism(sorted []*ExecutionNode) int {
	// Group by dependency layer (nodes with no deps = layer 0)
	layers := make(map[int]int)
	layer := make(map[string]int)
	maxParallel := 1

	for _, n := range sorted {
		maxDepLayer := 0
		for _, dep := range n.Dependencies {
			if l, ok := layer[dep]; ok && l >= maxDepLayer {
				maxDepLayer = l + 1
			}
		}
		layer[n.ID] = maxDepLayer
		layers[maxDepLayer]++
		if layers[maxDepLayer] > maxParallel {
			maxParallel = layers[maxDepLayer]
		}
	}

	// Ceiling-level parallelism: respect optimizer tuning
	if p := int(optimizer.Get("turbo_parallelism")); p > 0 && p < maxParallel {
		return p
	}
	return maxParallel
}

// ── Predictive Checkpointing ──

// ShouldCheckpoint determines whether the engine should insert a checkpoint
// at the current step, using passive intelligence from the Execution Genome.
func (e *Engine) ShouldCheckpoint(action string, category IntentCategory, attempt int) bool {
	// Always checkpoint on retry
	if attempt > 0 {
		return true
	}

	if e.genome == nil {
		// Default: checkpoint every 3 steps for long executions
		return false
	}

	// Genome-informed checkpointing
	return e.genome.ShouldCheckpoint(action, category)
}

// GetPlannedCheckpoints returns all checkpoint steps in a plan.
func (e *Engine) GetPlannedCheckpoints(plan *ExecutionPlan) []AssignedStep {
	var cps []AssignedStep
	for _, step := range plan.Steps {
		if step.Checkpoint {
			cps = append(cps, step)
		}
	}
	return cps
}

// ── Execution Genome (Passive Learning) ──

// ExecutionGenome records execution patterns and outcomes for passive learning.
// Every execution contributes: how long it took, which Cells/actions succeeded/failed,
// what the resource usage was, and what failure patterns emerged.
type ExecutionGenome struct {
	mu              sync.RWMutex
	actionOutcomes  map[string]actionStats   // actionType → stats
	providerRel     map[string]providerStats // providerType → stats
	failurePatterns map[string]failureStats  // failurePattern → stats
	maxRecords      int
}

type actionStats struct {
	TotalRuns     int           `json:"total_runs"`
	SuccessRuns   int           `json:"success_runs"`
	TotalDuration time.Duration `json:"total_duration"`
	AvgCost       float64       `json:"avg_cost"`
	LastRun       time.Time     `json:"last_run"`
}

type providerStats struct {
	TotalProvisions int     `json:"total_provisions"`
	SuccessRate     float64 `json:"success_rate"`
	AvgProvisionMs  float64 `json:"avg_provision_ms"`
}

type failureStats struct {
	Count    int       `json:"count"`
	LastSeen time.Time `json:"last_seen"`
	Pattern  string    `json:"pattern"`
}

// NewExecutionGenome creates a new execution genome store.
func NewExecutionGenome() *ExecutionGenome {
	return &ExecutionGenome{
		actionOutcomes:  make(map[string]actionStats),
		providerRel:     make(map[string]providerStats),
		failurePatterns: make(map[string]failureStats),
		maxRecords:      10000,
	}
}

// RecordOutcome records the result of an execution step for passive learning.
func (g *ExecutionGenome) RecordOutcome(action, provider string, success bool, duration time.Duration, cost float64, failurePattern string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	// Update action stats
	as := g.actionOutcomes[action]
	as.TotalRuns++
	if success {
		as.SuccessRuns++
	}
	as.TotalDuration += duration
	as.AvgCost = (as.AvgCost*float64(as.TotalRuns-1) + cost) / float64(as.TotalRuns)
	as.LastRun = time.Now()
	g.actionOutcomes[action] = as

	// Update provider reliability
	ps := g.providerRel[provider]
	ps.TotalProvisions++
	if success {
		ps.SuccessRate = (ps.SuccessRate*float64(ps.TotalProvisions-1) + 1) / float64(ps.TotalProvisions)
	} else {
		ps.SuccessRate = (ps.SuccessRate * float64(ps.TotalProvisions-1)) / float64(ps.TotalProvisions)
	}
	ps.AvgProvisionMs = (ps.AvgProvisionMs*float64(ps.TotalProvisions-1) + float64(duration.Milliseconds())) / float64(ps.TotalProvisions)
	g.providerRel[provider] = ps

	// Record failure pattern
	if !success && failurePattern != "" {
		fs := g.failurePatterns[failurePattern]
		fs.Count++
		fs.LastSeen = time.Now()
		fs.Pattern = failurePattern
		g.failurePatterns[failurePattern] = fs
	}

	// Prune if over limit
	if len(g.actionOutcomes) > g.maxRecords {
		// Keep only most recent entries
		for k := range g.actionOutcomes {
			delete(g.actionOutcomes, k)
			break
		}
	}
}

// ShouldCheckpoint returns true if the Genome's passive data suggests this
// action/category pair is failure-prone enough to warrant a checkpoint.
func (g *ExecutionGenome) ShouldCheckpoint(action string, category IntentCategory) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()

	as, ok := g.actionOutcomes[action]
	if !ok || as.TotalRuns < 5 {
		// Not enough data: use category-level heuristic
		switch category {
		case CategoryTrain, CategoryDeploy:
			return true // long-running = checkpoint
		default:
			return false
		}
	}

	// If success rate < 80%, checkpoint
	successRate := float64(as.SuccessRuns) / float64(as.TotalRuns)
	return successRate < 0.80
}

// ProviderReliability returns the historical reliability of a provider type (0.0-1.0).
func (g *ExecutionGenome) ProviderReliability(provType fleet.OfferingType) float64 {
	g.mu.RLock()
	defer g.mu.RUnlock()

	ps, ok := g.providerRel[string(provType)]
	if !ok || ps.TotalProvisions < 3 {
		return 0.5 // neutral default
	}
	return ps.SuccessRate
}

// Stats returns the genome's learning statistics.
func (g *ExecutionGenome) Stats() map[string]interface{} {
	g.mu.RLock()
	defer g.mu.RUnlock()

	totalActions := len(g.actionOutcomes)
	totalProviders := len(g.providerRel)
	totalFailures := 0
	for _, fs := range g.failurePatterns {
		totalFailures += fs.Count
	}

	avgSuccessRate := 0.0
	if totalActions > 0 {
		total := 0.0
		for _, as := range g.actionOutcomes {
			if as.TotalRuns > 0 {
				total += float64(as.SuccessRuns) / float64(as.TotalRuns)
			}
		}
		avgSuccessRate = total / float64(totalActions)
	}

	return map[string]interface{}{
		"actions_tracked":   totalActions,
		"providers_tracked": totalProviders,
		"failure_patterns":  totalFailures,
		"avg_success_rate":  avgSuccessRate,
	}
}

// ── Engine Status ──

// Status returns the engine's current status for Kernel/CLI display.
func (e *Engine) Status() map[string]interface{} {
	e.mu.RLock()
	defer e.mu.RUnlock()

	genomeStats := map[string]interface{}{}
	if e.genome != nil {
		genomeStats = e.genome.Stats()
	}

	return map[string]interface{}{
		"compiler_version":    e.compilerVersion,
		"total_intents":       e.totalIntents,
		"total_plans":         e.totalPlans,
		"total_checkpoints":   e.totalCheckpoints,
		"total_failures":      e.totalFailures,
		"avg_compile_time_ms": e.avgCompileTime.Milliseconds(),
		"last_compile":        e.lastCompileTime.Format(time.RFC3339),
		"genome":              genomeStats,
		"live_graphs":         len(e.graphs),
		"live_plans":          len(e.plans),
	}
}

// ── Helpers ──

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}

func clamp(v, min, max float64) float64 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func estimateStepCost(node *ExecutionNode, score float64) float64 {
	base := 0.01 // $0.01 base cost
	if score > 0.8 {
		base *= 0.8 // good match = cheaper
	}
	switch node.Action {
	case "provision":
		return base * 0.5
	case "execute":
		return base * 2.0
	case "verify":
		return base * 0.2
	case "checkpoint":
		return base * 0.3
	case "cleanup":
		return base * 0.1
	default:
		return base
	}
}

func estimateStepTime(node *ExecutionNode) time.Duration {
	switch node.Action {
	case "provision":
		return 30 * time.Second
	case "execute":
		return 5 * time.Minute
	case "verify":
		return 10 * time.Second
	case "checkpoint":
		return 5 * time.Second
	case "cleanup":
		return 5 * time.Second
	default:
		return 1 * time.Minute
	}
}

func estimateTotalTime(steps []AssignedStep) time.Duration {
	// Simple sequential estimate; future versions should account for parallelism
	var total time.Duration
	for _, s := range steps {
		switch s.Action {
		case "execute":
			total += 5 * time.Minute
		case "provision":
			total += 30 * time.Second
		default:
			total += 10 * time.Second
		}
	}
	return total
}

func sumCost(steps []AssignedStep) float64 {
	var total float64
	for _, s := range steps {
		total += s.EstimatedCost
	}
	return total
}

func countCheckpoints(steps []AssignedStep) int {
	count := 0
	for _, s := range steps {
		if s.Checkpoint {
			count++
		}
	}
	return count
}

// ── Ensure interfaces ──

var _ = context.Context(nil)
