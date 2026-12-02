---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 60
---

# Test Coverage Measurement Results

Date: 2026-07-08

## Summary

**Total statement coverage: 18.8%**

Under `rule.md` zero-trust verification, this is FAR from the "100% line coverage" claim that existed in documentation.

## Command Run

```bash
cd nexus && go test -coverprofile=coverage.out -covermode=atomic ./...
cd nexus && go tool cover -func=coverage.out | tail -1
```

## Package-Level Coverage Breakdown

### High Coverage Packages (>90%)
- kgraph: 100.0%
- genome: 97.8%
- scheduler: 97.8%
- digitaltwin: 96.3%
- knowledgefabric: 95.3%
- execintelligence: 94.8%
- cognitive: 93.1%
- livingcap: 93.9%
- secegn: 91.1%

### Good Coverage Packages (70-90%)
- autonomy: 88.2%
- blueprint: 88.9%
- executor: 84.5%
- fabrickernel: 83.7%
- intent: 80.0%
- capability: 80.2%
- ztp: 80.1%
- autoscaler: 77.2%
- healing: 76.9%
- execgraph: 75.1%
- audit: 73.5%
- predictor: 72.4%
- validate: 71.8%

### Moderate Coverage Packages (30-70%)
- apipublish: 61.0%
- output: 65.8%
- passive: 55.7%
- optimizer: 44.3%
- wireguard: 38.3%
- auth: 31.5%
- metrics: 31.5%

### Low Coverage Packages (<30%)
- inference: 29.5%
- market: 29.0%
- hermes: 26.6%
- semanticmemory: 24.8%
- federated: 24.3%
- fleet: 22.7%
- hypervisor: 22.5%
- notebook: 20.7%
- adaptivetransport: 19.0%
- workload: 19.1%
- reverse: 17.3%
- objectfabric: 16.5%
- backup: 15.5%
- learnsched: 10.0%
- turbo: 8.1%
- events: 5.0%
- gossip: 4.8%
- capsule: 4.4%
- gpumanager: 3.2%
- traceui: 3.0%
- hybridstate: 2.8%
- overlay: 2.8%
- consensus: 2.7%
- lb: 2.5%
- mount: 2.5%
- virtual: 2.5%
- provider: 2.2%
- distributedfabric: 2.1%
- vnc: 2.0%
- treeml: 1.7%
- deca: 1.6%
- universalcomputefabric: 1.4%
- cmd/server: 1.4%
- datalocality: 1.3%
- policy: 1.3%
- security: 1.2%
- tunnel: 1.1%
- controller: 1.0%
- netfabric: 0.9%
- storage: 0.8%
- cmd/fabric: 0.7%
- bot: 0.6%
- executioncognition: 0.6%
- dashboard: 0.5%
- lifecycle: 0.5%

## Analysis

### Strengths
- Core algorithmic packages (scheduler, genome, kgraph, cognitive) have excellent coverage
- Intelligence and execution engines have strong coverage
- Zero-trust verification packages (secegn) are well-tested

### Critical Gaps
- **Main server binary**: 1.4% coverage - this is the entry point and has minimal test coverage
- **CLI fabric binary**: 0.7% coverage - command-line interface has almost no tests
- **Infrastructure packages**: consensus (2.7%), storage (0.8%), overlay (2.8%), security (1.2%) have dangerously low coverage
- **Integration subsystems**: bot (0.6%), dashboard (0.5%), lifecycle (0.5%), controller (1.0%) are essentially untested

### Reality Check Under rule.md

Under `rule.md` zero-trust verification:
- **"100% line coverage"** claim was FALSE
- **Actual coverage: 18.8%** - less than 1/5 of code is tested
- Main binaries and critical infrastructure have <2% coverage
- Many packages exist only to pass "has at least one test" requirement

### What This Means

1. **Cannot claim production-ready** - 81.2% of code is untested
2. **Cannot claim ceiling-level** - coverage is far below industry standards
3. **High-coverage packages ARE real** - those 90%+ packages demonstrate capability
4. **Low-coverage packages need work** - especially server, CLI, security, consensus, storage

## Recommendation

To reach production-grade under rule.md:
1. Target 80% total coverage minimum (not 100%, which is often diminishing returns)
2. Require 90%+ coverage for: security, auth, consensus, storage, backup
3. Require 70%+ coverage for: server, CLI, all infrastructure packages
4. Accept lower coverage for: dashboard UI, bot commands, observability collectors

Current 18.8% is honest measurement, but insufficient for production claims.
