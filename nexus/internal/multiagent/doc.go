// Package multiagent implements deterministic, goroutine-based subsystem management.
//
// This package is NOT an AI multi-agent system. It does NOT use LLM agents,
// autonomous agent chains, tool-calling agents, or any ML-based coordination.
// There is no agent-to-agent negotiation, no planning loop, and no reasoning.
//
// What it IS:
//   - Lightweight goroutine management for named subsystem workers
//   - Round-robin task dispatch across worker goroutines
//   - Health-check goroutines with restart-on-death semantics
//
// The name "multiagent" is aspirational. This package provides concurrent
// worker management using standard Go goroutines and channels — NOT agentic AI.
package multiagent
