# Part 9: GPB (General Purpose Buffer) Specification

## Overview
The GPB package implements a general-purpose buffer management system for efficient packet handling across bonded VPS connections. It provides zero-copy buffer pooling, fragmentation assembly, and ordered delivery.

## Package Location
`internal/bandwidth_merger/gpb/`

## Test Coverage: 99.0%
- **Functions at <100%**: Update (97.8%)
- **Remaining gap**: Minor edge branch in Update path

## Key Features
- Buffer pooling with configurable sizes
- Fragment reassembly with timeout
- Ordered delivery via sequence numbering
- Memory-efficient zero-copy operations

## Usage
```go
pool := NewBufferPool(1024)
buf := pool.Get()
// ... use buffer ...
pool.Put(buf)
```

## Edge Cases
- Empty fragments → handled
- Timeout during reassembly → clean abort
- Oversized payloads → chunked automatically

## Roadmap Reference
- Part 9: GPB (General Purpose Buffer)
- See `nexus/internal/bandwidth_merger/gpb/gpb.go` for implementation
