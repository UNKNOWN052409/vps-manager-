# Part 14: Telemetry Specification

## Overview
The Telemetry package provides ring-buffer event storage, type-filtered queries, and snapshot-based metrics export for the bandwidth merger. It enables real-time monitoring of all bonded VPS connections.

## Package Location
`internal/bandwidth_merger/telemetry/`

## Test Coverage: 100.0%
All functions at 100% coverage.

## Key Components

### RingBuffer
- Fixed-size circular buffer (configurable, default 1000)
- Thread-safe via `sync.Mutex`
- `Push(Event)`: Add event, auto-wrap at capacity
- `Recent(n int)`: Last N events
- `RecentByType(eventType string, maxN int)`: Filtered by type
- `All()`: Snapshot of all stored events
- `Len()`: Current count
- `Reset()`: Clear all data

### Edge Cases
- Zero-size buffer → defaults to 1000
- Wrap at capacity → oldest events dropped
- `RecentByType` with maxN = 0 → returns empty
- `All()` on empty buffer → returns nil

## Roadmap Reference
- Part 14: Telemetry Engine
- See `nexus/internal/bandwidth_merger/telemetry/telemetry.go`
