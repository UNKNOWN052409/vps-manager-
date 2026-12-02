# Fix Execution Plan

## Priority Order (highest impact first)

1. **§5.1 Coverage ≥ 90%** — Test remaining unprotected functions
   - `handleStorageRequest` (HTTPS handler → easy with httptest)
   - `handleProxyClient` (HTTP CONNECT → real TCP test)
   - `startForwardProxy` / `startStorageServer` (TCP listeners)
   - Edge cache functions (utility functions)
   
2. **§9 Vault Structure** — Create missing vault files
   - gap_analysis.md for sentry + nexus
   - ceiling_benchmarks.md for sentry
   - references/ with paper citations

3. **§6 Self-Testing** — Run performance + security tests

4. **§10 Workflow** — Complete all checklists
