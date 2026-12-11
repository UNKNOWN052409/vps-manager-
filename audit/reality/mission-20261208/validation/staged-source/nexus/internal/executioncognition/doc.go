// Package executioncognition implements an intent-to-execution correlation tracker.
//
// This package is NOT a cognitive AI, reasoning engine, or knowledge system.
// It maintains a weighted registry of (intent → action) pairings with basic
// EWMA counters and success-rate heuristics. There is no LLM integration,
// no neural network, and no symbolic reasoning.
//
// What it IS:
//   - A deterministic map-based store with expiry and decay
//   - Correlation scoring via simple arithmetic (weighted averages)
//   - Heuristic fallback when no prior correlation exists
//
// The name "executioncognition" is aspirational. This package provides
// lightweight intent caching, NOT machine cognition.
package executioncognition
