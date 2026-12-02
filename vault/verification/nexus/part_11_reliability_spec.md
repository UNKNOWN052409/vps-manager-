# Part 11: Reliability Engine Specification

## Overview
The Reliability Engine provides chunk-level data integrity, retransmission, deduplication, and missing chunk detection for reliable bandwidth-merged VPS transfers.

## Package Location
`internal/bandwidth_merger/reliability/`

## Test Coverage: 100.0%
All functions at 100% coverage. Fully tested.

## Key Components

### ChunkManager
- Manages chunk state across bonded streams
- `NewChunkManager()` → create manager (zero args)
- `Add(id, data)` → register new chunk
- `Get(id)` → retrieve chunk by ID
- `SetState(id, state)` → update chunk state
- `Missing(have []string)` → returns chunks not in `have` list
- `FindMissing()` → returns all chunks with hash mismatches

### Reliability Metrics
- Retransmission counts
- Duplicate detection rate
- Missing chunk tracking
- End-to-end verification

## Edge Cases
- `FindMissing` with hash mismatch → correctly identifies corrupted chunks
- Empty `have` list → returns all chunks
- Duplicate `Add()` → overwrites existing
- Missing chunk with no data → returns ordered by sequence

## Roadmap Reference
- Part 11: Reliability Engine
- See `nexus/internal/bandwidth_merger/reliability/reliability.go`
