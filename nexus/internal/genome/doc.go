// Package genome implements the Execution Genome — long-term workload profiles that improve
// scheduling decisions through observed behavior tracking.
//
// Naming note: despite the package name, this is NOT a genomics or DNA-based system.
// It is a structured profile store (key-value records with EWMA-smoothed counters).
// Each workload has a profile referencing CPU behavior patterns, IO patterns, GPU
// affinity, provider affinity, migration history, failure signatures, and cache profile.
//
// The "genome" metaphor means: profiles grow more accurate with each execution as
// bounded statistical counters update. There is no genetic algorithm, no crossover,
// no mutation, no population evolution. The word "genome" here = profile.
//
// Future work may add actual ML-based profiling, but today every metric is:
//   - A counter (number of observations)
//   - An EWMA (exponentially weighted moving average)
//   - A last-seen timestamp
//   - Categorical labels (provider, region, instance type)
package genome
