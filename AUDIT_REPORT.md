# Fabric by Fancide - Full Codebase Audit Report

> Date: 2026-07-16
> Scope: 6 Go modules, 836 .go files, ~168K lines, 363 test files, 12 shell scripts

## Executive Summary

Overall: 7.0/10 - 4 concrete failures

PASS: Build (all 6 modules), Architecture (79/79 wired)
WARN: Security (1 CVE), Gaps (2 stale claims), Docs, Deps
FAIL: Vet (1 pkg bond), Tests (2 pkgs digitaltwin+lifecycle), Shell (omegavps.sh)

## Key Findings

### 1. digitaltwin tests broken (MISSED BY CODER)
twin_test.go calls AddNode/GetNode/HasNode - none exist on *Twin.
Current API: SyncFromReal, SimulatePlacement, SimulateFailure, Snapshot, Stats.

### 2. CVE-2024-7531 unfixed in chaos/harness
gorilla/websocket v1.5.1 vs v1.5.3 everywhere else. STATUS.md claim partially false.

### 3. bond.go vet failure
bond_test.go:196: range var p copies lock (Peer has sync.Mutex). Return []*Peer.

### 4. omegavps.sh (1250 lines) has no set -e or set -u

### 5. lifecycle TestTTLPreDrain flaky (timing)

## All Commands

- Build all 6 modules: EXIT 0 PASS
- Vet all 6 modules: EXIT 1 FAIL
- Test nexus clean cache: EXIT 1 FAIL
- Test protocol: EXIT 0 PASS
- Test client: EXIT 0 PASS
- Test sentry: EXIT 0 PASS
- Test chaos/harness: EXIT 0 PASS
- Test scale_test: EXIT 0 PASS
