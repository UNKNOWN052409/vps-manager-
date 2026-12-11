// Package execintelligence implements heuristic passive execution scheduling.
//
// This package is NOT an intelligence engine, AI planner, or ML-based scheduler.
// It does NOT learn from past executions, does NOT use neural networks, and
// does NOT integrate with any LLM or AI system.
//
// What it IS:
//   - A priority-queue based scheduler with fixed weight tiers
//   - Deterministic FIFO with priority gating
//   - Health-state gating (only schedules on alive nodes)
//
// The name "execintelligence" is aspirational. This package provides
// priority-queue scheduling with basic heuristics, NOT artificial intelligence.
package execintelligence
