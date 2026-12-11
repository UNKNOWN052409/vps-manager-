// Package netfabric implements the Adaptive Network Fabric — continuously
// optimizing routing based on RTT, jitter, congestion, and packet loss.
//
// The fabric maintains a weighted graph of network paths between nodes.
// It uses dynamic path selection based on real-time measurements and
// historical performance data.
package netfabric

import (
	"math"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/optimizer"
)

// ── Path Metrics ──

// PathMetrics represents measured network conditions between two nodes.
type PathMetrics struct {
	FromNode   string    `json:"from_node"`
	ToNode     string    `json:"to_node"`
	RTTMs      float64   `json:"rtt_ms"`
	JitterMs   float64   `json:"jitter_ms"`
	PacketLoss float64   `json:"packet_loss"` // 0.0-1.0
	Bandwidth  float64   `json:"bandwidth_mbps"`
	Congestion float64   `json:"congestion"` // 0.0-1.0 (1.0 = fully congested)
	Timestamp  time.Time `json:"timestamp"`
}

// PathQuality computes an overall quality score (0.0-1.0) for a path.
// The transport_path_weight optimizer parameter controls how aggressively
// the fabric penalizes poor paths. At high weight (0.95), even small
// degradation triggers path switching. At low weight (0.05), the fabric
// tolerates congestion and sticks with the current path.
func (pm PathMetrics) PathQuality() float64 {
	// Read transport sensitivity from the optimizer (range 0.05-0.95).
	// This is the ceiling-level tuning knob for transport aggressiveness.
	// Higher = more sensitive to degradation (switch paths aggressively)
	// Lower = more tolerant (stick with current path longer)
	sensitivity := optimizer.Get("transport_path_weight")
	if sensitivity <= 0 {
		sensitivity = 0.5 // default middle ground
	}
	if sensitivity < 0.05 {
		sensitivity = 0.05
	}
	if sensitivity > 0.95 {
		sensitivity = 0.95
	}

	score := 1.0

	// RTT penalty: <5ms = perfect, >200ms = unusable
	// Higher sensitivity = harsher penalty
	if pm.RTTMs > 200 {
		score -= 0.5 * (0.5 + sensitivity)
	} else if pm.RTTMs > 50 {
		score -= 0.2 * (0.5 + sensitivity)
	}

	// Jitter penalty
	if pm.JitterMs > 50 {
		score -= 0.2 * (0.5 + sensitivity)
	} else if pm.JitterMs > 20 {
		score -= 0.1 * (0.5 + sensitivity)
	}

	// Packet loss penalty
	if pm.PacketLoss > 0.05 {
		score -= 0.3 * (0.5 + sensitivity)
	} else if pm.PacketLoss > 0.01 {
		score -= 0.1 * (0.5 + sensitivity)
	}

	// Congestion penalty
	score -= pm.Congestion * 0.5 * (0.5 + sensitivity)

	return math.Max(0.01, score)
}

// ── Network Fabric ──

// Fabric optimizes network routing across all nodes.
type Fabric struct {
	mu      sync.RWMutex
	paths   map[string]map[string]*PathMetrics // from → to → metrics
	weights map[string]map[string]float64      // from → to → weight (for routing)
}

// NewFabric creates the adaptive network fabric.
func NewFabric() *Fabric {
	return &Fabric{
		paths:   make(map[string]map[string]*PathMetrics),
		weights: make(map[string]map[string]float64),
	}
}

// RecordMetrics feeds a network measurement into the fabric.
func (f *Fabric) RecordMetrics(pm PathMetrics) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.paths[pm.FromNode] == nil {
		f.paths[pm.FromNode] = make(map[string]*PathMetrics)
	}
	if f.weights[pm.FromNode] == nil {
		f.weights[pm.FromNode] = make(map[string]float64)
	}

	// EWMA smoothing
	existing, ok := f.paths[pm.FromNode][pm.ToNode]
	smoothRTT := pm.RTTMs
	if ok {
		alpha := 0.3
		smoothRTT = alpha*pm.RTTMs + (1-alpha)*existing.RTTMs
	}

	f.paths[pm.FromNode][pm.ToNode] = &PathMetrics{
		FromNode:   pm.FromNode,
		ToNode:     pm.ToNode,
		RTTMs:      smoothRTT,
		JitterMs:   pm.JitterMs,
		PacketLoss: pm.PacketLoss,
		Bandwidth:  pm.Bandwidth,
		Congestion: pm.Congestion,
		Timestamp:  time.Now(),
	}

	// Update routing weight (inverse of path quality)
	f.weights[pm.FromNode][pm.ToNode] = 1.0 - pm.PathQuality()
}

// BestPath returns the best path to a destination based on current metrics.
func (f *Fabric) BestPath(fromNode, toNode string) *PathMetrics {
	f.mu.RLock()
	defer f.mu.RUnlock()

	if paths, ok := f.paths[fromNode]; ok {
		if pm, ok := paths[toNode]; ok {
			return pm
		}
	}

	// Try all paths, find the best one
	var best *PathMetrics
	bestQuality := -1.0

	for _, paths := range f.paths {
		if pm, ok := paths[toNode]; ok {
			q := pm.PathQuality()
			if q > bestQuality {
				bestQuality = q
				best = pm
			}
		}
	}

	return best
}

// Route finds the optimal path through the network (multi-hop aware).
// Returns the sequence of nodes to traverse.
func (f *Fabric) Route(fromNode, toNode string) []string {
	f.mu.RLock()
	defer f.mu.RUnlock()

	// Dijkstra's shortest path using weight as cost
	type nodeState struct {
		cost     float64
		previous string
		visited  bool
	}

	nodes := make(map[string]*nodeState)
	for from := range f.weights {
		nodes[from] = &nodeState{cost: math.MaxFloat64}
		for to := range f.weights[from] {
			if nodes[to] == nil {
				nodes[to] = &nodeState{cost: math.MaxFloat64}
			}
		}
	}

	if _, ok := nodes[fromNode]; !ok {
		nodes[fromNode] = &nodeState{cost: 0}
	}
	if _, ok := nodes[toNode]; !ok {
		return nil
	}

	nodes[fromNode].cost = 0

	for {
		// Find unvisited node with lowest cost
		current := ""
		minCost := math.MaxFloat64
		for id, state := range nodes {
			if !state.visited && state.cost < minCost {
				current = id
				minCost = state.cost
			}
		}

		if current == "" || current == toNode {
			break
		}

		nodes[current].visited = true

		// Update neighbors
		if neighbors, ok := f.weights[current]; ok {
			for neighbor, weight := range neighbors {
				if ns, ok := nodes[neighbor]; ok && !ns.visited {
					newCost := nodes[current].cost + weight
					if newCost < ns.cost {
						ns.cost = newCost
						ns.previous = current
					}
				}
			}
		}
	}

	// Reconstruct path
	var path []string
	current := toNode
	for current != "" {
		path = append(path, current)
		if nodes[current] == nil || current == fromNode {
			break
		}
		current = nodes[current].previous
	}

	// Reverse
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}

	return path
}

// AllPaths returns all known network paths.
func (f *Fabric) AllPaths() []PathMetrics {
	f.mu.RLock()
	defer f.mu.RUnlock()

	var out []PathMetrics
	for _, targets := range f.paths {
		for _, pm := range targets {
			if pm != nil {
				out = append(out, *pm)
			}
		}
	}
	return out
}

// Stats returns network fabric statistics.
func (f *Fabric) Stats() map[string]interface{} {
	paths := f.AllPaths()
	avgRTT := 0.0
	avgJitter := 0.0
	avgLoss := 0.0
	if len(paths) > 0 {
		for _, p := range paths {
			avgRTT += p.RTTMs
			avgJitter += p.JitterMs
			avgLoss += p.PacketLoss
		}
		n := float64(len(paths))
		avgRTT /= n
		avgJitter /= n
		avgLoss /= n
	}

	return map[string]interface{}{
		"known_paths":   len(paths),
		"avg_rtt_ms":    math.Round(avgRTT*10) / 10,
		"avg_jitter_ms": math.Round(avgJitter*10) / 10,
		"avg_loss_pct":  math.Round(avgLoss*1000) / 10,
	}
}
