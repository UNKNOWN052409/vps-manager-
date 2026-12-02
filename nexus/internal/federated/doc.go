// Package federated implements arithmetic weighted aggregation of node metrics.
//
// This package is NOT a federated machine learning (FedAvg) system.
// It does NOT train models across nodes, does NOT implement gradient
// aggregation, and does NOT run any ML runtime.
//
// What it IS:
//   - Weighted averaging of numeric metrics (CPU, RAM, disk) across nodes
//   - Simple interpolation for missing data points
//   - Threshold-based gating for aggregated values
//
// The name "federated" is aspirational. This package provides deterministic
// multi-node metric aggregation, NOT distributed ML training.
package federated
