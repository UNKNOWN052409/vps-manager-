// Package kgraph implements the Global Resource Knowledge Graph — a semantic
// graph of every resource in the system. Nodes represent resources (compute,
// storage, network, data), edges represent relationships (locality, dependency,
// affinity, historical behavior).
//
// The knowledge graph enables:
//   - Locality-aware placement (data→compute proximity scoring)
//   - Dependency tracking (which services depend on which resources)
//   - Historical behavior patterns (node reliability, failure correlations)
//   - Relationship queries for the scheduler and optimizer
package kgraph

import (
	"sort"
	"sync"
	"time"
)

// ── Types ──

// NodeType categorizes resources in the knowledge graph.
type NodeType string

const (
	TypeCompute  NodeType = "compute"
	TypeStorage  NodeType = "storage"
	TypeNetwork  NodeType = "network"
	TypeData     NodeType = "data"
	TypeService  NodeType = "service"
	TypeProvider NodeType = "provider"
	TypeRegion   NodeType = "region"
	TypeUser     NodeType = "user"
)

// EdgeType categorizes relationships between graph nodes.
type EdgeType string

const (
	EdgeLocality     EdgeType = "locality"      // physically close
	EdgeDependsOn    EdgeType = "depends_on"    // A depends on B
	EdgeAffinity     EdgeType = "affinity"      // A prefers to be near B
	EdgeAntiAffinity EdgeType = "anti_affinity" // A must avoid B
	EdgeContains     EdgeType = "contains"      // A contains B
	EdgeConnectedTo  EdgeType = "connected_to"  // network connection
	EdgeOwnedBy      EdgeType = "owned_by"      // ownership
)

// GraphNode is a resource in the knowledge graph.
type GraphNode struct {
	ID         string                 `json:"id"`
	Type       NodeType               `json:"type"`
	Label      string                 `json:"label"`
	Properties map[string]interface{} `json:"properties"`
	CreatedAt  time.Time              `json:"created_at"`
	UpdatedAt  time.Time              `json:"updated_at"`
	Version    uint64                 `json:"version"`
}

// Edge is a relationship between two graph nodes.
type Edge struct {
	SourceID  string                 `json:"source_id"`
	TargetID  string                 `json:"target_id"`
	Type      EdgeType               `json:"type"`
	Weight    float64                `json:"weight"` // relationship strength (0.0-1.0)
	Metadata  map[string]interface{} `json:"metadata,omitempty"`
	UpdatedAt time.Time              `json:"updated_at"`
}

// ── Knowledge Graph ──

// Graph is the global resource knowledge graph.
type Graph struct {
	mu      sync.RWMutex
	nodes   map[string]*GraphNode
	edges   map[string]map[string][]*Edge // source → target → edges
	nodeIdx map[NodeType][]string         // type → node IDs
}

// NewGraph creates a knowledge graph.
func NewGraph() *Graph {
	return &Graph{
		nodes:   make(map[string]*GraphNode),
		edges:   make(map[string]map[string][]*Edge),
		nodeIdx: make(map[NodeType][]string),
	}
}

// AddNode registers a resource in the graph.
func (g *Graph) AddNode(id string, nt NodeType, label string, props map[string]interface{}) *GraphNode {
	g.mu.Lock()
	defer g.mu.Unlock()

	n := &GraphNode{
		ID:         id,
		Type:       nt,
		Label:      label,
		Properties: props,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
		Version:    1,
	}
	g.nodes[id] = n
	g.nodeIdx[nt] = append(g.nodeIdx[nt], id)
	return n
}

// GetNode retrieves a node by ID.
func (g *Graph) GetNode(id string) *GraphNode {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.nodes[id]
}

// AddEdge creates a relationship between two nodes.
func (g *Graph) AddEdge(sourceID, targetID string, et EdgeType, weight float64) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if _, ok := g.edges[sourceID]; !ok {
		g.edges[sourceID] = make(map[string][]*Edge)
	}

	edge := &Edge{
		SourceID:  sourceID,
		TargetID:  targetID,
		Type:      et,
		Weight:    weight,
		UpdatedAt: time.Now(),
	}
	g.edges[sourceID][targetID] = append(g.edges[sourceID][targetID], edge)
}

// GetEdges returns all edges from a source node.
func (g *Graph) GetEdges(sourceID string) []*Edge {
	g.mu.RLock()
	defer g.mu.RUnlock()

	var out []*Edge
	if targets, ok := g.edges[sourceID]; ok {
		for _, edges := range targets {
			out = append(out, edges...)
		}
	}
	return out
}

// FindByType returns all nodes of a given type.
func (g *Graph) FindByType(nt NodeType) []*GraphNode {
	g.mu.RLock()
	defer g.mu.RUnlock()

	var out []*GraphNode
	for _, id := range g.nodeIdx[nt] {
		if n, ok := g.nodes[id]; ok {
			out = append(out, n)
		}
	}
	return out
}

// FindNearest finds nodes of a target type that are closest (by locality edges) to a source node.
// Used by the Execution Locality Engine to move computation to data.
func (g *Graph) FindNearest(sourceID string, targetType NodeType, limit int) []*GraphNode {
	g.mu.RLock()
	defer g.mu.RUnlock()

	type scored struct {
		node  *GraphNode
		score float64
	}

	var candidates []scored
	for _, n := range g.nodes {
		if n.Type != targetType || n.ID == sourceID {
			continue
		}

		// Score based on edge relationships
		score := 0.0
		if targets, ok := g.edges[sourceID]; ok {
			for _, edges := range targets {
				for _, edge := range edges {
					if edge.TargetID == n.ID {
						if edge.Type == EdgeLocality {
							score += edge.Weight * 10
						}
						if edge.Type == EdgeAffinity {
							score += edge.Weight * 5
						}
						if edge.Type == EdgeConnectedTo {
							score += edge.Weight * 3
						}
					}
				}
			}
		}

		// Data locality bonus: if source is compute and target is data
		if g.nodes[sourceID] != nil && g.nodes[sourceID].Type == TypeCompute && n.Type == TypeData {
			score += 1.0
		}

		if score > 0 {
			candidates = append(candidates, scored{node: n, score: score})
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})

	if limit > 0 && len(candidates) > limit {
		candidates = candidates[:limit]
	}

	out := make([]*GraphNode, len(candidates))
	for i, c := range candidates {
		out[i] = c.node
	}
	return out
}

// UpdateNodeProperties updates properties of a node.
func (g *Graph) UpdateNodeProperties(id string, props map[string]interface{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if n, ok := g.nodes[id]; ok {
		for k, v := range props {
			n.Properties[k] = v
		}
		n.UpdatedAt = time.Now()
		n.Version++
	}
}

// RecordHistoricalBehavior records a reliability observation for a node.
func (g *Graph) RecordHistoricalBehavior(nodeID string, reliable bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	n, ok := g.nodes[nodeID]
	if !ok {
		return
	}

	// Track running reliability score
	if n.Properties == nil {
		n.Properties = make(map[string]interface{})
	}

	total, _ := n.Properties["total_observations"].(float64)
	success, _ := n.Properties["success_observations"].(float64)

	total++
	if reliable {
		success++
	}

	n.Properties["total_observations"] = total
	n.Properties["success_observations"] = success
	n.Properties["reliability"] = success / total
	n.UpdatedAt = time.Now()
	n.Version++
}

// Stats returns graph statistics.
func (g *Graph) Stats() map[string]interface{} {
	g.mu.RLock()
	defer g.mu.RUnlock()

	typeCounts := make(map[NodeType]int)
	for _, n := range g.nodes {
		typeCounts[n.Type]++
	}

	edgeCount := 0
	for _, targets := range g.edges {
		for _, edges := range targets {
			edgeCount += len(edges)
		}
	}

	return map[string]interface{}{
		"nodes":      len(g.nodes),
		"edges":      edgeCount,
		"by_type":    typeCounts,
		"updated_at": time.Now(),
	}
}
