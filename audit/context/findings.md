# Findings — 2026-12-07

Authoritative outcome and limitations are in [report.md](report.md), with the complete scorecard and machine-readable ledgers linked there. The initial worktree was already modified; candidate removals required exact baseline bytes and excluded directories containing modified/untracked work.

The minimal root condition won the preregistered pruning rule. Additional context was mostly unopened. Selected runtime invariants now have properties and bounded proofs; historical coverage remains incomplete. All six modules passed post-deletion build/vet/ordinary tests. Sentry ownership changes passed exact pre-fix regressions and the subsequent ordinary suite. Full race and complete lint follow-up are in progress.
