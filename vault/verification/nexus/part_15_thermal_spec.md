# Part 15: Thermal Engine Specification

## Overview
The Thermal Engine monitors and adapts to system thermal conditions — CPU temperature, load, memory, and battery state — to prevent throttling and maintain consistent bandwidth merger throughput.

## Package Location
`internal/bandwidth_merger/thermal/`

## Test Coverage: 96.6% (target: 100%)

## Key Components

### Engine
- Background monitor goroutine for periodic sampling
- `NewEngine()` → creates stopped engine
- `Start()` → begins monitoring loop
- `Stop()` → stops loop gracefully
- `Running()` → returns engine state
- `Metrics()` → returns current `SystemMetrics` snapshot

### SystemMetrics
- `CPUTemp int`: 0–150°C range
- `CPULoad int`: 0–100% range
- `MemUsed / MemTotal`: MB values
- `BatteryPct int`: 0–100%
- `Valid()`: returns false if any value out of realistic range

### Thermal Zones
- `ZoneCool` (0): Safe
- `ZoneNormal` (1): Normal operation
- `ZoneWarm` (2): Slight throttling begins
- `ZoneHot` (3): Heavy throttling
- `ZoneCritical` (4): Emergency shutdown

### Degradation Levels
- `DegNone` (0): No degradation
- `DegCompression` (1): Reduce compression ratio
- `DegChunk` (2): Reduce chunk size
- `DegStream` (3): Reduce stream count
- `DegQueue` (4): Limit queue depth
- `DegPacing` (5): Add pacing delay
- `DegMinimum` (6): Minimum viable operation

### Cap Levels
- `CapUltraLow` (0): Minimal throughput
- `CapLow` (1): Reduced operation
- `CapMedium` (2): Balanced
- `CapHigh` (3): Near-maximum
- `CapExtreme` (4): Full performance

### Hysteresis
- `NewHysteresis(threshold, gap, minSamples)`: Creates threshold detector
- `Sample(value)`: Returns true when value crosses threshold consistently
- Prevents rapid toggling on noisy sensors

### EWMA (Exponentially Weighted Moving Average)
- `NewEWMA(alpha)`: Creates smoother with given factor
- `Update(value)`: Adds new sample
- `Value()`: Returns current smoothed value

### DeviceProfile
- `NewDeviceProfile(name)`: Creates named device profile
- Tracks device-specific thermal characteristics

## Edge Cases
- New engine not running → `Metrics()` returns nil
- Zero SystemMetrics → `Valid()` returns false
- CPULoad > 100 or CPUTemp > 150 → invalid
- Double Start/Stop → safe no-op
- Hysteresis with 0 minSamples → always triggers on first above-threshold

## Roadmap Reference
- Part 15: Thermal Engine
- See `nexus/internal/bandwidth_merger/thermal/engine.go`
