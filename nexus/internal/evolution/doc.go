// Package evolution implements the Evolution Engine — a meta-loop that closes the Fabric
// autonomy cycle: Telemetry → Benchmark → Knowledge → Digital Twin → Policy Evolution →
// Architecture Evolution → Runtime Evolution → Validation.
//
// Naming note: despite the package name, this is not evolutionary ML (genetic algorithms,
// NEAT, NeuroEvolution). It is a deterministic proposal-and-validate system:
//   - Generates "proposal" configs from observed patterns
//   - Benchmarks proposals against known-good baselines
//   - Evolves runtime behavior through policy/architecture/config changes
//   - Validates outcomes before full rollout
//
// The "evolution" here is operational, not genetic. Each cycle propagates successful
// config patterns while rolling back regressions. No population, no crossover, no
// mutation operators. The name is aspirational — future work may add real evolution,
// but today it is a deterministic feedback loop.
//
// Compare with: execintelligence (passive planner), multiagent (coordinator), digitaltwin (simulation).
package evolution
