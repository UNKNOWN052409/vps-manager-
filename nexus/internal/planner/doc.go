// Package planner implements the Intent Planner — the component that converts
// compiled intents into optimal execution plans by scoring Cells, respecting
// constraints (budget, deadline, resources), and producing traceable decisions.
//
// The planner is Phase B of the Intent Runtime roadmap. It sits between the
// Intent Compiler (which turns user goals into execution DAGs) and the
// Execution Broker (which dispatches steps to Cells).
//
// Design principles:
//   - Deterministic scoring — same inputs always produce the same ranking
//   - Transparent decisions — every plan includes a DecisionChain explaining why
//     each Cell was selected or rejected
//   - Constraint-first — budget/deadline violations cause explicit plan rejection
//     rather than silent overruns
//   - Passive-intelligence native — uses historical execution data (genome) to
//     adjust reliability and cost estimates, no AI required
//
// Scoring dimensions (weighted):
//    1. Capability fit (0.0–1.0) — how well the Cell matches workload requirements
//    2. Cost efficiency (0.0–1.0) — how cheap the Cell is relative to the budget
//    3. Reliability (0.0–1.0) — historical success rate from the Execution Genome
//    4. Data locality (0.0–1.0) — whether required datasets are already on the Cell
//    5. Affinity/anti-affinity (0.0 or 1.0) — hard constraints for pinned workloads
//
// The planner always records every candidate and its scoring breakdown, making
// every placement decision auditable through the Trace system.
//
// Usage:
//
//	pl := planner.New(reliabilitySource, dataLocalityQuerier)
//	result, err := pl.Plan(ctx, cells, myIntent, dataIDs)
//	// result.Candidates explains why each Cell was chosen or rejected
//	// result.ExecutionPlan contains Cell assignments per step
package planner
