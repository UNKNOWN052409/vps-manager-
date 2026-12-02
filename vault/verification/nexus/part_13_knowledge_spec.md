# Part 13: Knowledge Engine Specification

## Overview
The Knowledge Engine provides device profiling, confidence tracking, trend analysis, warm start optimization, capability caching, failure database, and rollback memory for adaptive bandwidth optimization.

## Package Location
`internal/bandwidth_merger/knowledge/`

## Test Coverage: 93.2%
- **Functions at <100%**: ReportSuccess (85.7%), Record (90.0%), evictOldest (0.0%), minInt (0.0%), maxInt (0.0%)
- **Remaining gaps**: evictOldest (internal failure database cleanup), minInt/maxInt (unused utility functions)

## Key Components

### DeviceProfile
- Tracks OS, arch, CPU/Memory/Storage/Network class
- Transfer history: avg CPU, thermal, RTT, utility
- Preferred: chunk size, streams, compression
- Auto-expires after `DefaultProfileTTL` (7 days)
- `UpdateFromTransfer()` applies learnings from completed transfers
- `ExtendTTL()` refreshes expiry

### ProfileManager
- Thread-safe map of deviceID → DeviceProfile
- `Get(deviceID)` → auto-removes expired profiles
- `Set(profile)` → upserts with eviction at capacity
- `Count()` → number of stored profiles
- `Cleanup()` → removes expired profiles

### ConfidenceManager
- Per-parameter confidence tracking (0.01 – 1.0)
- `ReportSuccess(param)` → asymptotic approach to 1.0
- `ReportFailure(param)` → asymptotic approach to 0.01 (never zero)
- `High(param)` → confidence ≥ 0.7
- `Low(param)` → confidence < 0.3
- Rate: `ConfidenceChangeRate` = 0.1

### TrendEngine
- Add samples, analyze direction (up/down/stable)
- Window-based with configurable max size
- Statistical slope and stddev calculation

### FailureDatabase
- `Record(type, detail)` → auto-evicts at capacity
- `HasFailure(type, within)` → check recent failures
- `FailureCount(type, detail)` → exact count
- `Cleanup(maxAge)` → removes aged entries
- `MaxFailureRecords` limit with automatic eviction

### RollbackMemory
- `Save(chunkSize, streams, compression, budget)` → snapshot state
- `Rollback()` → returns last stable state (nil if none)
- `HasState()` → check if state exists
- `Clear()` → reset state

## Edge Cases
- Empty trend → return TrendStable
- First ReportSuccess from 0 → confidence = 0.1
- FailureDatabase at capacity → evict oldest
- Rollback before Save → returns nil

## Roadmap Reference
- Part 13: Knowledge Engine
- See `nexus/internal/bandwidth_merger/knowledge/knowledge.go`
