# Part 10: Performance Engine Specification

## Overview
The Performance Engine manages buffer pools, queue scheduling, and adaptive ticker-based pacing for bandwidth-optimized data transfer across VPS links.

## Package Location
`internal/bandwidth_merger/performance/`

## Test Coverage: 100.0%
All functions at 100% coverage. No uncovered code paths.

## Key Components

### BufferPool
- Size-tiered buffer pools (256B, 512B, 1KB, 2KB, 4KB, 8KB, 16KB, 32KB, 64KB)
- Zero-copy Get/Put with automatic pool selection
- `PutSmall()` optimizes zeroing to first 256 bytes
- Thread-safe via `sync.Pool`

### Queue[T]
- Typed, bounded channels with TrySend/Receive/TryReceive
- `Dropped()` counter for overflow monitoring
- `Close()` for graceful shutdown

### AdaptiveTicker
- Mode-based intervals: Maximum (10ms), Balanced (50ms), PowerSaving (200ms), Safe (500ms)
- `Reset(mode)` for runtime adaptation

### QueueManager
- Six pre-configured queues: Network, Compression, Storage, Telemetry, Recovery, Priority
- Type-safe access via `QueueType` enum

## Edge Cases
- nil buffer in `Put()` → silently ignored
- Zero-size Get → defaults to minimum pool size
- Unknown QueueType → returns nil
- Full queue TrySend → increments dropped counter

## Roadmap Reference
- Part 10: Performance Engine
- See `nexus/internal/bandwidth_merger/performance/performance.go`
