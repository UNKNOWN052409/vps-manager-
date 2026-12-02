# Part 17: Bandwidth Math Specification

## Overview
The bandwidth merger uses deterministic, statistical algorithms for path selection, load distribution, and quality estimation. No AI, no ML. Pure math.

## EWMA Smoothing

### RTT Estimation
```
rttEWMA = sample                     (first sample)
rttEWMA = (1-α)·rttEWMA + α·sample  (subsequent)
α = 0.125
```

Initial guess: 50ms. Updates per probe response (5s interval).

### Loss Rate
```
lossRate = packetsLost / packetsSent
lossEWMA = lossRate                  (first sample)
lossEWMA = (1-α)·lossEWMA + α·lossRate
```

### Bandwidth
```
bwEWMA = bps                         (first sample)  
bwEWMA = (1-α)·bwEWMA + α·bps
```

Initial guess: 100 Mbps. Updated from probe response payload.

## 5-Tuple Hashing

Consistent flow-to-peer mapping using FNV-1a 64-bit hash:

```
hash = FNV-1a(srcIP || dstIP || srcPort || dstPort || proto)
peerIndex = hash % nPeers
```

Ensures same TCP/UDP flow always maps to same peer.

## Weighted Round-Robin

When hashing produces index ≥ nPeers:

```
pick = (time.Now().UnixNano() % totalWeight) + 1
cumulative = 0
for each peer:
  cumulative += peer.Weight
  if pick <= cumulative: return peer
```

## Confidence Engine
```
ReportSuccess:
  v += 0.1 · (1 - v)    (asymptotic to 1.0)
  
ReportFailure:
  v -= 0.1 · v           (asymptotic to 0.01, never zero)

High threshold: ≥ 0.7
Low threshold:  < 0.3  
```

## Hysteresis
```
threshold: trigger point
gap:       deadband below threshold for deactivation
minSamples: consecutive above-threshold samples before trigger
```

Prevents oscillation on noisy thermal/capacity sensors.

## Performance Budget
Adaptive allocation across:
- CPU budget: proportional to available capacity
- Memory budget: proportional to available RAM
- Network budget: proportional to bandwidth estimate
- Thermal budget: inversely proportional to temperature

## Route Scoring
```
score = w1·(1 - lossRate) + w2·(1/(1+rttMs)) + w3·(bwMbps/1000)
w1 = 0.4, w2 = 0.3, w3 = 0.3
```

Higher score → preferred path.

## Roadmap Reference
- Part 17: Bandwidth Math
- See `nexus/internal/bandwidth_merger/bond/bond.go`
- See `nexus/internal/bandwidth_merger/knowledge/knowledge.go`
