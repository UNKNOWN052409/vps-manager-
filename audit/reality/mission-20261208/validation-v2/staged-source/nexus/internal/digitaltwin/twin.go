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
	"math"
	"sync"
	"time"

	"github.com/omega-vps/protocol"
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
		// Gate on LIVE twin utilization, not a hardcoded pass: compute the
		// fleet-wide CPU/RAM headroom from synced real nodes.
		totalNodes := 0
		loadedNodes := 0
		cpuSum, ramSum := 0.0, 0.0
		now := t.currentTime()
		for _, n := range t.nodes {
			if issue := twinEvidenceIssue(n, now); issue != "" {
				return false, 0, []string{fmt.Sprintf("node %s: %s", n.ID, issue)}, nil
			}
			if cpu, ram, _ := twinResourceTotals(n); cpu <= 0 || ram <= 0 || !validTwinLoad(n.CPULoad) || !validTwinLoad(n.RAMUsed) {
				return false, 0, []string{fmt.Sprintf("node %s has unknown CPU/RAM capacity or load", n.ID)}, nil
			}
			totalNodes++
			cpuSum += n.CPULoad
			ramSum += n.RAMUsed
			if n.CPULoad > 0.8 || n.RAMUsed > 0.8 {
				loadedNodes++
			}
		}
		if totalNodes == 0 {
			return false, 0.0, []string{"twin has no synced nodes — cannot evaluate evolution impact"}, nil
		}
		if loadedNodes > 0 {
			return false, 0.0, []string{fmt.Sprintf("%d/%d nodes overloaded (CPU/RAM > 80%%), cannot evolve", loadedNodes, totalNodes)}, nil
		}
		avgCPU := cpuSum / float64(totalNodes)
		avgRAM := ramSum / float64(totalNodes)
		// Score = remaining headroom: a fleet idling at 10% scores ~0.9,
		// one running at 70% scores ~0.3.
		score := 1.0 - (avgCPU+avgRAM)/2
		return true, score, nil, nil
	default:
		return true, 0.5, []string{fmt.Sprintf("unknown change type: %s", changeType)}, nil
	}
}

// simulatePlacementLocked performs the actual placement simulation with pre-acquired lock.
func (t *Twin) simulatePlacementLocked(workloadID, nodeID string, params map[string]interface{}) *SimulationResult {
	cpuReq := 1.0
	ramReq := 512
	diskReq := 1024
	if raw, exists := params["cpu_req"]; exists {
		switch value := raw.(type) {
		case float64:
			cpuReq = value
		case int:
			cpuReq = float64(value)
		default:
			cpuReq = -1
		}
	}
	if raw, exists := params["ram_req"]; exists {
		ramReq = twinRequestMB(raw)
	}
	if raw, exists := params["disk_mb"]; exists {
		diskReq = twinRequestMB(raw)
	}

	if workloadID == "" {
		workloadID = "wl-" + fmt.Sprintf("%d", len(t.workloads))
	}
	if nodeID == "" {
		return &SimulationResult{Feasible: false, Score: 0, Issues: []string{"node_id required"}}
	}

	node, exists := t.nodes[nodeID]
	if !exists {
		// A simulation against a node the twin has never synced is not
		// runnable — inventing phantom hardware here would make every
		// result meaningless. Callers must SyncFromReal / UpdateNodeFromReal
		// from live fleet state first.
		return &SimulationResult{
			Feasible: false,
			Score:    0,
			Issues:   []string{fmt.Sprintf("node %s not in twin: sync real fleet state before simulating", nodeID)},
		}
	}

	if issue := twinEvidenceIssue(node, t.currentTime()); issue != "" {
		return &SimulationResult{Score: 0, Issues: []string{issue}}
	}
	issues := []string{}
	warnings := []string{}

	cpuTotal, ramTotal, diskTotal := twinResourceTotals(node)
	ramCurrent := node.RAMUsed
	headroomIssue := ""
	if node.Capacity != nil {
		warnings = append(warnings, "Visible ceilings support a best-effort simulation; hidden constraints, contention, sample age and reservations require separate admission checks.")
		// Host utilization does not measure cgroup headroom. Use the sampled
		// byte headroom for both the RAM load calculation and the request bound.
		available, known := node.Capacity.BestEffortMemoryAvailable()
		if known {
			ramCurrent = 0
			if ramTotal > 0 {
				ramCurrent = 1 - float64(available)/float64(1<<20)/ramTotal
			}
		}
		if ramReq > 0 {
			if !known {
				headroomIssue = "RAM headroom is unknown"
			} else if int64(ramReq) > available/(1<<20) {
				issues = append(issues, "RAM request exceeds sampled visible headroom")
			}
		}
	}
	newCPULoad, cpuIssue := twinPlacementLoad(node.CPULoad, cpuReq, cpuTotal, "CPU")
	newRAMUsed, ramIssue := twinPlacementLoad(ramCurrent, float64(ramReq), ramTotal, "RAM")
	newDiskUsed, diskIssue := twinPlacementLoad(node.DiskUsed, float64(diskReq), diskTotal, "Disk")
	if headroomIssue != "" {
		ramIssue = headroomIssue
	}
	for _, issue := range []string{cpuIssue, ramIssue, diskIssue} {
		if issue != "" {
			issues = append(issues, issue)
		}
	}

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
	if cpuIssue != "" || ramIssue != "" || diskIssue != "" {
		score = 0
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
	now := t.currentTime()
	if issue := twinEvidenceIssue(node, now); issue != "" {
		return &SimulationResult{Score: 0, Issues: []string{issue}}
	}
	cpuTotal, _, _ := twinResourceTotals(node)
	if cpuTotal <= 0 || !validTwinLoad(node.CPULoad) {
		return &SimulationResult{Score: 0, Issues: []string{"Failed node CPU capacity/load is unknown"}}
	}

	affectedWorkloads := len(node.Workloads)
	totalCapacity := 0.0
	for _, n := range t.nodes {
		if n.ID != nodeID && twinEvidenceIssue(n, now) == "" {
			cpu, _, _ := twinResourceTotals(n)
			if cpu > 0 && validTwinLoad(n.CPULoad) {
				totalCapacity += cpu * math.Max(0, 1-n.CPULoad)
			}
		}
	}

	neededCapacity := cpuTotal * node.CPULoad
	if !validTwinLoad(neededCapacity) || !validTwinLoad(totalCapacity) {
		return &SimulationResult{Score: 0, Issues: []string{"CPU absorption calculation exceeds finite range"}}
	}
	survivable := totalCapacity >= neededCapacity
	score, coverage := 0.0, 100.0
	if neededCapacity > 0 {
		coverage = math.Min(100, totalCapacity/neededCapacity*100)
		if totalCapacity > 0 {
			score = math.Min(1, neededCapacity/totalCapacity)
		} else {
			score = 1
		}
	}

	result := &SimulationResult{
		Feasible:   survivable,
		Score:      score,
		AfterState: fmt.Sprintf("Node %s failed. %d workloads affected. %.0f%% of capacity can absorb.", nodeID, affectedWorkloads, coverage),
	}

	if !survivable {
		result.Issues = []string{fmt.Sprintf("Insufficient capacity to absorb %s failure: need %.1f cores, have %.1f free", nodeID, neededCapacity, totalCapacity)}
	}

	return result
}

// ── Twin Node ──

// TwinNode is a simulated compute node in the digital twin.
type TwinNode struct {
	Capacity *protocol.CapacityEnvelope `json:"capacity,omitempty"`
	// SampleAtUnixMS is the original load observation time, never receipt time.
	// Ingestion must retain invalid metric sentinels (negative loads). Nodes with
	// no envelope and no sample metadata are explicit simulation declarations only.
	SampleAtUnixMS int64    `json:"sample_at_unix_ms,omitempty"`
	ID             string   `json:"id"`
	CPUCores       int      `json:"cpu_cores"`
	RAMMB          int      `json:"ram_mb"`
	DiskMB         int      `json:"disk_mb"`
	CPULoad        float64  `json:"cpu_load"`  // 0.0-1.0
	RAMUsed        float64  `json:"ram_used"`  // 0.0-1.0
	DiskUsed       float64  `json:"disk_used"` // 0.0-1.0
	Workloads      []string `json:"workloads"` // workload IDs running on this node
	Reliable       bool     `json:"reliable"`  // twin might simulate failure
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
	mu               sync.RWMutex
	now              func() time.Time
	nodes            map[string]*TwinNode
	workloads        map[string]*TwinWorkload
	snapshots        []string // history of simulation summaries
	overloadDetected bool     // true if any placement simulation detected overload
}

// NewTwin creates the digital twin.
func NewTwin() *Twin {
	return NewTwinWithClock(time.Now)
}

// NewTwinWithClock injects the consumer clock; nil uses the current time.
// Observation timestamps must still come from the original measurements.
func NewTwinWithClock(now func() time.Time) *Twin {
	if now == nil {
		now = time.Now
	}
	return &Twin{
		now:       now,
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
			capacity, _ := n["capacity"].(*protocol.CapacityEnvelope)
			if raw := n["capacity"]; raw != nil && capacity == nil {
				// An unrecognized envelope cannot fall through to legacy capacity.
				capacity = &protocol.CapacityEnvelope{}
			}
			sampleAt := int64(0)
			if raw, exists := n["sample_at_unix_ms"]; exists {
				sampleAt = twinSampleTimestamp(raw)
			}
			observed := capacity != nil || sampleAt != 0
			node := normalizeTwinNode(TwinNode{
				Capacity:       capacity,
				SampleAtUnixMS: sampleAt,
				ID:             id,
				CPUCores:       toInt(n["cpu_cores"]),
				RAMMB:          toInt(n["ram_mb"]),
				DiskMB:         toInt(n["disk_mb"]),
				CPULoad:        twinObservedLoad(n["cpu_load"], observed),
				RAMUsed:        twinObservedLoad(n["ram_used"], observed),
				DiskUsed:       twinObservedLoad(n["disk_used"], observed),
			})
			t.nodes[id] = &node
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

// UpdateNodeFromReal incrementally mirrors one live node into the twin.
// Called from the heartbeat ingestion path so the twin always reflects the
// real fleet instead of drifting on invented defaults.
func (t *Twin) UpdateNodeFromReal(node TwinNode) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if node.ID == "" {
		return
	}
	node = normalizeTwinNode(node)
	existing, ok := t.nodes[node.ID]
	if !ok {
		existing = &TwinNode{ID: node.ID}
		t.nodes[node.ID] = existing
	}
	// Preserve twin-local workload assignment lists; refresh the measured
	// reality from the heartbeat.
	wls := existing.Workloads
	reliable := existing.Reliable
	*existing = node
	existing.ID = node.ID
	existing.Workloads = wls
	existing.Reliable = reliable
}

// RemoveNode withdraws a disconnected or removed node from future simulations.
// The fleet lifecycle owner must call this when liveness is revoked.
func (t *Twin) RemoveNode(nodeID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.nodes, nodeID)
}

// SimulatePlacement tests what would happen if a workload is placed on a node.
func (t *Twin) SimulatePlacement(workloadID, nodeID string) *SimulationResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	workload, ok := t.workloads[workloadID]
	if !ok {
		return &SimulationResult{Score: 0, Issues: []string{fmt.Sprintf("Workload %s not found in twin", workloadID)}}
	}
	return t.simulatePlacementLocked(workloadID, nodeID, map[string]interface{}{
		"cpu_req": workload.CPUReq,
		"ram_req": workload.RAMReq,
		"disk_mb": workload.DiskReq,
	})
}

// SimulateFailure tests what happens if a node fails.
func (t *Twin) SimulateFailure(nodeID string) *SimulationResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.simulateFailureLocked(nodeID)
}

// Snapshot saves the current twin state for comparison.
func (t *Twin) Snapshot() string {
	t.mu.Lock()
	defer t.mu.Unlock()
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
	now := t.currentTime()
	for _, n := range t.nodes {
		if twinEvidenceIssue(n, now) != "" {
			continue
		}
		if cpu, ram, _ := twinResourceTotals(n); cpu > 0 && ram > 0 && validTwinLoad(n.CPULoad) && validTwinLoad(n.RAMUsed) && n.CPULoad < 0.8 && n.RAMUsed < 0.8 {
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

func (t *Twin) currentTime() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

// Match the fleet consumer policy without treating recent receipt as evidence.
func twinObservationCurrent(atUnixMS int64, now time.Time) bool {
	if atUnixMS <= 0 || now.UnixMilli() <= 0 {
		return false
	}
	age := now.Sub(time.UnixMilli(atUnixMS))
	return age >= -5*time.Second && age <= 2*time.Minute
}

func twinEvidenceIssue(node *TwinNode, now time.Time) string {
	if node.Capacity != nil && !twinObservationCurrent(node.Capacity.AtUnixMS, now) {
		return "CPU/RAM capacity is unknown: sample timestamp is missing, stale, or too far in the future"
	}
	if (node.Capacity != nil || node.SampleAtUnixMS != 0) && !twinObservationCurrent(node.SampleAtUnixMS, now) {
		return "CPU/RAM/Disk load is unknown: sample timestamp is missing, stale, or too far in the future"
	}
	return ""
}

func twinSampleTimestamp(raw interface{}) int64 {
	switch value := raw.(type) {
	case int64:
		if value > 0 {
			return value
		}
	case int:
		if value > 0 {
			return int64(value)
		}
	case float64:
		if value > 0 && validTwinLoad(value) && value < float64(math.MaxInt64) && value == math.Trunc(value) {
			return int64(value)
		}
	}
	return -1 // present but unrecognized metadata must not become a fixture
}

func twinObservedLoad(raw interface{}, observed bool) float64 {
	if observed {
		switch raw.(type) {
		case int, float64:
		default:
			return -1
		}
	}
	return toFloat(raw)
}

func toInt(v interface{}) int {
	switch val := v.(type) {
	case int:
		return val
	case float64:
		if !validTwinLoad(val) || val >= float64(^uint(0)>>1) {
			return 0
		}
		return int(val)
	default:
		return 0
	}
}

func toFloat(v interface{}) float64 {
	switch val := v.(type) {
	case float64:
		return val
	case int:
		return float64(val)
	default:
		return 0
	}
}

func toString(v interface{}) string {
	s, _ := v.(string)
	return s
}

func normalizeTwinNode(node TwinNode) TwinNode {
	if node.CPUCores < 0 {
		node.CPUCores = 0
	}
	if node.RAMMB < 0 {
		node.RAMMB = 0
	}
	if node.DiskMB < 0 {
		node.DiskMB = 0
	}
	node.Capacity = protocol.CloneCapacityEnvelope(node.Capacity)
	if node.Capacity != nil {
		// The typed envelope is authoritative; unknown effective legacy fields
		// stay zero, including when a visible bound is useful for best effort.
		node.CPUCores, node.RAMMB = 0, 0
		if cpu, ok := node.Capacity.BestEffortCPU(); ok && node.Capacity.CPUMillicores.State == protocol.CapacityMeasured && cpu/1000 <= int64(^uint(0)>>1) {
			node.CPUCores = int(cpu / 1000)
		}
		if ram, ok := node.Capacity.BestEffortMemory(); ok && node.Capacity.MemoryTotalBytes.State == protocol.CapacityMeasured && ram/(1<<20) <= int64(^uint(0)>>1) {
			node.RAMMB = int(ram / (1 << 20))
		}
	}
	return node
}

// twinResourceTotals uses fractional millicores/bytes when a typed envelope is
// present. Legacy positive declarations remain compatible only without one.
func twinResourceTotals(node *TwinNode) (cpu, ramMB, diskMB float64) {
	cpu = math.Max(0, float64(node.CPUCores))
	ramMB = math.Max(0, float64(node.RAMMB))
	diskMB = math.Max(0, float64(node.DiskMB))
	if node.Capacity != nil {
		cpu, ramMB = 0, 0
		if value, ok := node.Capacity.BestEffortCPU(); ok {
			cpu = float64(value) / 1000
		}
		if value, ok := node.Capacity.BestEffortMemory(); ok {
			ramMB = float64(value) / float64(1<<20)
		}
	}
	return
}

func validTwinLoad(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

func twinRequestMB(raw interface{}) int {
	switch value := raw.(type) {
	case int:
		return value
	case float64:
		if !validTwinLoad(value) || math.Ceil(value) >= float64(^uint(0)>>1) {
			return -1
		}
		return int(math.Ceil(value))
	default:
		return -1
	}
}

func twinPlacementLoad(current, request, total float64, resource string) (float64, string) {
	if !validTwinLoad(current) || !validTwinLoad(request) {
		return 0, resource + " load/request is unknown or invalid"
	}
	if request == 0 {
		return current, ""
	}
	if total <= 0 || math.IsNaN(total) || math.IsInf(total, 0) {
		return current, resource + " capacity is unknown or zero"
	}
	load := current + request/total
	if math.IsNaN(load) || math.IsInf(load, 0) || load > math.MaxFloat64/100 {
		return current, resource + " load calculation exceeds finite range"
	}
	return load, ""
}
