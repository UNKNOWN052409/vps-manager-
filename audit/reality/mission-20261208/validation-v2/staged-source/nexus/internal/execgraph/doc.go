// Package execgraph implements the Execution Graph Runtime — a DAG-based execution engine
// with replay, checkpointing, and speculative execution support.
//
// Naming note: "execgraph" is an abbreviation of "execution graph". Despite the name, this
// is not a graph database, knowledge graph, or ML graph computation system. It is a
// deterministic DAG scheduler for workload task orchestration.
//
// The execution graph represents a workload as a directed acyclic graph of tasks. Each task
// has inputs, outputs, and dependencies. The runtime:
//   - Schedules tasks respecting dependency order
//   - Checkpoints intermediate results for replay
//   - Supports speculative execution (run ahead of confirmed inputs)
//   - Can replay from any checkpoint for recovery
//   - Tracks lineage for debugging and auditing
//
// The "graph" here = DAG of execution steps, not a semantic/knowledge/property graph.
package execgraph
