// Package digitaltwin implements the Digital Twin Cluster — a real-time simulation
// of the entire infrastructure that runs before applying any change.
//
// The digital twin mirrors the state of every node, workload, and network path.
// Before any scheduling decision, resource change, or configuration update,
// the change is simulated on the twin. If the simulation shows negative effects,
// the change is blocked or modified.
//
// This is "what-if" infrastructure: you see the outcome before it happens.
package digitaltwin

import (
	"fmt"
	"log/slog"
	"math"
	"sync"
)

// Twist: implement evolution.TwinSimulator interface methods
// so the digital twin can be used directly as an evolution engine twin.

// SimulateChange implements the TwinSimulator interface expected by evolution.Engine.
// It routes to the appropriate simulation based on changeType.
func (t *Twin) SimulateChange(changeType string, params map[string]interface{}) (bool, float64, []string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	switch changeType {
	case "placement":
		wlID, _ := params["workload_id"].(string)
		nodeID, _ := params["node_id"].(string)
		result := t.simulatePlacementLocked(wlID, nodeID, params)
		return result.Feasible, result.Score, result.Issues, nil
	case "failure", "node_failure":
		nodeID, _ := params["node_id"].(string)
		result := t.simulateFailureLocked(nodeID)
		return result.Feasible, result.Score, result.Issues, nil
	case "policy_evolution", "architecture_evolution", "evolution_pace":
		// If any placement simulation detected overload, block policy changes.
		if t.overloadDetected {
			return false, 0.0, []string{"cluster has overloaded placements, cannot evolve policies"}, nil
		}
		return true, 0.8, nil, nil
	default:
		return true, 0.5, []string{fmt.Sprintf("unknown change type: %s", changeType)}, nil
	}
}

// simulatePlacementLocked performs the actual placement simulation with pre-acquired lock.
func (t *Twin) simulatePlacementLocked(workloadID, nodeID string, params map[string]interface{}) *SimulationResult {
	cpuReq := 1.0
	ramReq := 512
	diskReq := 1024
	if v, ok := params["cpu_req"].(float64); ok {
		cpuReq = v
	}
	if v, ok := params["ram_req"].(float64); ok {
		ramReq = int(v)
	} else if v, ok := params["ram_req"].(int); ok {
		ramReq = v
	}
	if v, ok := params["disk_mb"].(float64); ok {
		diskReq = int(v)
	} else if v, ok := params["disk_mb"].(int); ok {
		diskReq = v
	}

	if workloadID == "" {
		workloadID = "wl-" + fmt.Sprintf("%d", len(t.workloads))
	}
	if nodeID == "" {
		return &SimulationResult{Feasible: false, Score: 0, Issues: []string{"node_id required"}}
	}

	node, exists := t.nodes[nodeID]
	if !exists {
		// Auto-create node from params
		cpuCores := 4
		ramMB := 8192
		diskMB := 102400
		if v, ok := params["cpu_cores"].(float64); ok {
			cpuCores = int(v)
		} else if v, ok := params["cpu_cores"].(int); ok {
			cpuCores = v
		}
		if v, ok := params["ram_mb"].(float64); ok {
			ramMB = int(v)
		} else if v, ok := params["ram_mb"].(int); ok {
			ramMB = v
		}
		if v, ok := params["disk_mb"].(float64); ok {
			diskMB = int(v)
		} else if v, ok := params["disk_mb"].(int); ok {
			diskMB = v
		}

		node = &TwinNode{
			ID:       nodeID,
			CPUCores: cpuCores,
			RAMMB:    ramMB,
			DiskMB:   diskMB,
			Reliable: true,
		}
		t.nodes[nodeID] = node
	}

	issues := []string{}
	warnings := []string{}

	newCPULoad := node.CPULoad + cpuReq/float64(node.CPUCores)
	newRAMUsed := node.RAMUsed + float64(ramReq)/float64(node.RAMMB)
	newDiskUsed := node.DiskUsed + float64(diskReq)/float64(node.DiskMB)

	if newCPULoad > 1.0 {
		issues = append(issues, fmt.Sprintf("CPU would be overloaded: %.0f%%", newCPULoad*100))
	}
	if newRAMUsed > 1.0 {
		issues = append(issues, fmt.Sprintf("RAM would be overloaded: %.0f%%", newRAMUsed*100))
	}
	if newDiskUsed > 1.0 {
		issues = append(issues, fmt.Sprintf("Disk would be overloaded: %.0f%%", newDiskUsed*100))
	}
	if newCPULoad > 0.8 {
		warnings = append(warnings, fmt.Sprintf("CPU would be high: %.0f%%", newCPULoad*100))
	}

	score := 1.0
	if newCPULoad > 0.8 {
		score -= 0.3
	}
	if newRAMUsed > 0.8 {
		score -= 0.3
	}
	if newDiskUsed > 0.8 {
		score -= 0.2
	}
	if !node.Reliable {
		score -= 0.2
	}
	if score < 0 {
		score = 0
	}

	if newCPULoad > 1.0 || newRAMUsed > 1.0 || newDiskUsed > 1.0 {
		t.overloadDetected = true
	}

	return &SimulationResult{
		Feasible:   len(issues) == 0,
		Score:      score,
		Issues:     issues,
		Warnings:   warnings,
		AfterState: fmt.Sprintf("CPU=%.0f%%, RAM=%.0f%%, Disk=%.0f%%", newCPULoad*100, newRAMUsed*100, newDiskUsed*100),
	}
}

// OverloadDetected returns whether any placement simulation flagged overload.
func (t *Twin) OverloadDetected() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.overloadDetected
}

// simulateFailureLocked performs the actual failure simulation with pre-acquired lock.
func (t *Twin) simulateFailureLocked(nodeID string) *SimulationResult {
	node, ok := t.nodes[nodeID]
	if !ok {
		return &SimulationResult{Feasible: false, Score: 0, Issues: []string{"Node not found"}}
	}

	affectedWorkloads := len(node.Workloads)
	totalCapacity := 0.0
	for _, n := range t.nodes {
		if n.ID != nodeID {
			totalCapacity += float64(n.CPUCores) * (1 - n.CPULoad)
		}
	}

	neededCapacity := float64(node.CPUCores) * node.CPULoad
	survivable := totalCapacity >= neededCapacity

	result := &SimulationResult{
		Feasible:   survivable,
		Score:      neededCapacity / math.Max(totalCapacity, 1),
		AfterState: fmt.Sprintf("Node %s failed. %d workloads affected. %.0f%% of capacity can absorb.", nodeID, affectedWorkloads, math.Min(100, totalCapacity/neededCapacity*100)),
	}

	if !survivable {
		result.Issues = []string{fmt.Sprintf("Insufficient capacity to absorb %s failure: need %.1f cores, have %.1f free", nodeID, neededCapacity, totalCapacity)}
	}

	return result
}

// ── Twin Node ──

// TwinNode is a simulated compute node in the digital twin.
type TwinNode struct {
	ID        string   `json:"id"`
	CPUCores  int      `json:"cpu_cores"`
	RAMMB     int      `json:"ram_mb"`
	DiskMB    int      `json:"disk_mb"`
	CPULoad   float64  `json:"cpu_load"`  // 0.0-1.0
	RAMUsed   float64  `json:"ram_used"`  // 0.0-1.0
	DiskUsed  float64  `json:"disk_used"` // 0.0-1.0
	Workloads []string `json:"workloads"` // workload IDs running on this node
	Reliable  bool     `json:"reliable"`  // twin might simulate failure
}

// ── Twin Workload ──

// TwinWorkload is a simulated workload in the digital twin.
type TwinWorkload struct {
	ID           string  `json:"id"`
	Label        string  `json:"label"`
	CPUReq       float64 `json:"cpu_req"`  // CPU cores needed
	RAMReq       int     `json:"ram_req"`  // MB
	DiskReq      int     `json:"disk_req"` // MB
	AssignedNode string  `json:"assigned_node,omitempty"`
}

// ── Simulation ──

// SimulationResult shows the outcome of a proposed change.
type SimulationResult struct {
	Feasible   bool     `json:"feasible"`
	Score      float64  `json:"score"` // 0.0-1.0
	Issues     []string `json:"issues,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
	AfterState string   `json:"after_state"` // summary of simulated state
}

// ── Twin Cluster ──

// Twin mirrors the real cluster for safe simulation.
type Twin struct {
	mu        sync.RWMutex
	nodes     map[string]*TwinNode
	workloads map[string]*TwinWorkload
	snapshots []string // history of simulation summaries
	overloadDetected bool // true if any placement simulation detected overload
}

// NewTwin creates the digital twin.
func NewTwin() *Twin {
	return &Twin{
		nodes:     make(map[string]*TwinNode),
		workloads: make(map[string]*TwinWorkload),
	}
}

// SyncFromReal synchronizes the twin with real cluster state.
func (t *Twin) SyncFromReal(realNodes map[string]interface{}, realWorkloads map[string]interface{}) {
	t.mu.Lock()
	defer t.mu.Unlock()

	// Clear and rebuild from real state
	t.nodes = make(map[string]*TwinNode)
	t.workloads = make(map[string]*TwinWorkload)

	for id, data := range realNodes {
		if n, ok := data.(map[string]interface{}); ok {
			t.nodes[id] = &TwinNode{
				ID:       id,
				CPUCores: toInt(n["cpu_cores"]),
				RAMMB:    toInt(n["ram_mb"]),
				DiskMB:   toInt(n["disk_mb"]),
			}
		}
	}

	for id, data := range realWorkloads {
		if w, ok := data.(map[string]interface{}); ok {
			t.workloads[id] = &TwinWorkload{
				ID:    id,
				Label: toString(w["label"]),
			}
		}
	}
}

// SimulatePlacement tests what would happen if a workload is placed on a node.
func (t *Twin) SimulatePlacement(workloadID, nodeID string) *SimulationResult {
	t.mu.Lock()
	defer t.mu.Unlock()

	workload, ok := t.workloads[workloadID]
	if !ok {
		return &SimulationResult{
			Feasible: false,
			Score:    0,
			Issues:   []string{fmt.Sprintf("Workload %s not found in twin", workloadID)},
		}
	}

	node, ok := t.nodes[nodeID]
	if !ok {
		return &SimulationResult{
			Feasible: false,
			Score:    0,
			Issues:   []string{fmt.Sprintf("Node %s not found in twin", nodeID)},
		}
	}

	issues := []string{}
	warnings := []string{}

	// Simulate resource allocation
	newCPULoad := node.CPULoad + workload.CPUReq/float64(node.CPUCores)
	newRAMUsed := node.RAMUsed + float64(workload.RAMReq)/float64(node.RAMMB)
	newDiskUsed := node.DiskUsed + float64(workload.DiskReq)/float64(node.DiskMB)

	if newCPULoad > 1.0 {
		issues = append(issues, fmt.Sprintf("CPU would be overloaded: %.0f%%", newCPULoad*100))
	}
	if newRAMUsed > 1.0 {
		issues = append(issues, fmt.Sprintf("RAM would be overloaded: %.0f%%", newRAMUsed*100))
	}
	if newDiskUsed > 1.0 {
		issues = append(issues, fmt.Sprintf("Disk would be overloaded: %.0f%%", newDiskUsed*100))
	}
	if newCPULoad > 0.8 {
		warnings = append(warnings, fmt.Sprintf("CPU would be high: %.0f%%", newCPULoad*100))
	}

	// Score: how healthy would the node be after placement?
	score := 1.0
	if newCPULoad > 0.8 {
		score -= 0.3
	}
	if newRAMUsed > 0.8 {
		score -= 0.3
	}
	if newDiskUsed > 0.8 {
		score -= 0.2
	}
	// Reliability penalty
	if !node.Reliable {
		score -= 0.2
	}
	if score < 0 {
		score = 0
	}

	feasible := len(issues) == 0

	// Log simulation
	slog.Info("DigitalTwin simulated placement", "workload", workloadID, "node", nodeID, "feasible", feasible, "score", score)


	// Mark overload if any dimension exceeds capacity
	if newCPULoad > 1.0 || newRAMUsed > 1.0 || newDiskUsed > 1.0 {
		t.overloadDetected = true
	}

	return &SimulationResult{
		Feasible:   feasible,
		Score:      score,
		Issues:     issues,
		Warnings:   warnings,
		AfterState: fmt.Sprintf("CPU=%.0f%%, RAM=%.0f%%, Disk=%.0f%%", newCPULoad*100, newRAMUsed*100, newDiskUsed*100),
	}
}

// SimulateFailure tests what happens if a node fails.
func (t *Twin) SimulateFailure(nodeID string) *SimulationResult {
	t.mu.Lock()
	defer t.mu.Unlock()

	node, ok := t.nodes[nodeID]
	if !ok {
		return &SimulationResult{Feasible: false, Score: 0, Issues: []string{"Node not found"}}
	}

	affectedWorkloads := len(node.Workloads)
	totalCapacity := 0.0
	for _, n := range t.nodes {
		if n.ID != nodeID {
			totalCapacity += float64(n.CPUCores) * (1 - n.CPULoad)
		}
	}

	neededCapacity := float64(node.CPUCores) * node.CPULoad
	survivable := totalCapacity >= neededCapacity

	result := &SimulationResult{
		Feasible:   survivable,
		Score:      neededCapacity / math.Max(totalCapacity, 1),
		AfterState: fmt.Sprintf("Node %s failed. %d workloads affected. %.0f%% of capacity can absorb.", nodeID, affectedWorkloads, math.Min(100, totalCapacity/neededCapacity*100)),
	}

	if !survivable {
		result.Issues = []string{fmt.Sprintf("Insufficient capacity to absorb %s failure: need %.1f cores, have %.1f free", nodeID, neededCapacity, totalCapacity)}
	}

	return result
}

// Snapshot saves the current twin state for comparison.
func (t *Twin) Snapshot() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	summary := fmt.Sprintf("%d nodes, %d workloads", len(t.nodes), len(t.workloads))
	t.snapshots = append(t.snapshots, summary)
	if len(t.snapshots) > 10 {
		t.snapshots = t.snapshots[1:]
	}
	return summary
}

// Stats returns digital twin statistics.
func (t *Twin) Stats() map[string]interface{} {
	t.mu.RLock()
	defer t.mu.RUnlock()

	healthyNodes := 0
	for _, n := range t.nodes {
		if n.CPULoad < 0.8 && n.RAMUsed < 0.8 {
			healthyNodes++
		}
	}

	return map[string]interface{}{
		"nodes":         len(t.nodes),
		"workloads":     len(t.workloads),
		"healthy_nodes": healthyNodes,
		"snapshots":     len(t.snapshots),
	}
}

// ── Helpers ──

func toInt(v interface{}) int {
	switch val := v.(type) {
	case int:
		return val
	case float64:
		return int(val)
	default:
		return 0
	}
}

func toString(v interface{}) string {
	s, _ := v.(string)
	return s
}
