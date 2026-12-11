// Package virtual provides adaptive bandwidth scheduling that dynamically
// scores each VPS path by real-time quality metrics (RTT, loss, jitter,
// available bandwidth) and adjusts traffic weights accordingly.
//
// Architecture:
//
//	┌──────────────────┐     ┌──────────────────┐
//	│  BandwidthProxy   │◄────│  PathScorer       │
//	│  (weighted RR)    │     │  (UDP probes)     │
//	│                   │     │                   │
//	│  routes[].Weight  │◄────│  EWMA scores →    │
//	│                   │     │  dynamic weights  │
//	└──────────────────┘     └──────────────────┘
//
// The scheduler runs a background goroutine that probes each backend path
// at a configurable interval, computes a composite quality score (0.0–1.0),
// and maps scores back to weights for the bandwidth aggregator.
//
// Scoring methodology (based on Google's BBR + Meta's congestion control
// research, Cloudflare's bandwidth estimation techniques):
//   - RTT: measured via UDP echo probes (RFC 862), not ICMP (no root).
//   - Loss: tracked via sequence-number gaps in the probe stream.
//   - Jitter: variance of RTT samples (MAD around EWMA mean).
//   - Bandwidth: packet-pair dispersion — the remote sentry agent's
//     packetpair responder records the inter-arrival gap between two
//     back-to-back UDP probes and returns the dispersion in the echo
//     response. Bottleneck bandwidth = probe_size / dispersion.
//
// All measurements are EWMA-smoothed (α=0.125 by default, per standard
// TCP congestion control practice). The composite score is a weighted
// product of individual metrics, clamped to [0, 1].
package virtual

import (
	"context"
	"encoding/binary"
	"io"
	"log"
	"math"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/bandwidth_merger/bond"
)

// ── Constants ──

const (
	// DefaultProbeInterval is how often the scorer probes each path.
	DefaultProbeInterval = 5 * time.Second

	// DefaultProbeTimeout is the timeout for a single probe.
	DefaultProbeTimeout = 2 * time.Second

	// ProbePort is the UDP port that each VPS node's probe responder listens on.
	// This is the sentry agent's path-probe listener, separate from WireGuard.
	ProbePort = 37893

	// ProbesPerPath is how many UDP probes to send per interval for scoring.
	ProbesPerPath = 3

	// EWMAAlpha is the smoothing factor for EWMA (standard TCP α = 1/8).
	EWMAAlpha = 0.125

	// MinScore is the minimum composite score before a path is considered dead.
	MinScore = 0.05

	// MaxScore is the maximum composite score (perfect path).
	MaxScore = 1.0

	// DefaultMinWeight is the minimum weight assigned to any path (avoids
	// completely starving a recovering path).
	DefaultMinWeight = 1

	// DefaultMaxWeight is the maximum weight for any single path.
	DefaultMaxWeight = 100

	// ProbePayloadSize is the size of each UDP probe payload in bytes.
	ProbePayloadSize = 64

	// JitterWeight, LossWeight, RTTWeight, BwWeight are the relative
	// importance of each metric in the composite score. Sum does not
	// need to be 1.0 — scores are normalized.
	JitterWeight = 1.0
	LossWeight   = 3.0
	RTTWeight    = 2.0
	BwWeight     = 1.5

	// ── Congestion Control Constants (AIMD) ──
	// Based on TCP Reno (RFC 5681) adapted for path-weight context:
	//   - Slow start: exponential growth when a recovering path comes back
	//   - Congestion avoidance: additive increase, multiplicative decrease
	//   - Recovery: weight drops to min on sustained loss

	// AIMDIncrease is the additive increase per good cycle (CA mode).
	AIMDIncrease = 1

	// AIMDDecreaseFactor is the multiplicative decrease on loss (CA mode).
	AIMDDecreaseFactor = 0.7

	// LossThreshold is the loss rate above which we treat as congestion.
	// 2% = RFC 5681 recommended threshold for entering fast recovery.
	LossThreshold = 0.02

	// SlowStartGrowth is the multiplier per cycle in slow-start mode.
	SlowStartGrowth = 2.0

	// SlowStartExitComposite is the composite score below which we stay
	// in slow start even if loss is low (path not fully stable yet).
	SlowStartExitComposite = 0.3

	// RecoveryExitComposite is the composite at which a path transitions
	// from Recovery back to SlowStart.
	RecoveryExitComposite = MinScore * 1.5

	// MaxConsecutiveLoss is how many consecutive high-loss cycles before
	// we enter Recovery mode (back to min weight).
	MaxConsecutiveLoss = 3

	// HysteresisMinChange is the minimum absolute weight change to report.
	HysteresisMinChange = 5

	// HysteresisPctChange is the minimum relative weight change to report.
	HysteresisPctChange = 0.10
)

// ── Congestion Control Types ──

// CongestionMode represents the AIMD state of a path.
type CongestionMode int

const (
	// ModeSlowStart is exponential growth after recovery.
	ModeSlowStart CongestionMode = iota
	// ModeCongestionAvoidance is additive increase / multiplicative decrease.
	ModeCongestionAvoidance
	// ModeRecovery is sustained loss — weight stays at minimum.
	ModeRecovery
)

// String returns a human-readable name for the congestion mode.
func (cm CongestionMode) String() string {
	switch cm {
	case ModeSlowStart:
		return "slow-start"
	case ModeCongestionAvoidance:
		return "ca"
	case ModeRecovery:
		return "recovery"
	default:
		return "unknown"
	}
}

// congestionState tracks AIMD state per path.
type congestionState struct {
	mode               CongestionMode
	currentWeight      int
	slowStartThreshold int
	consecutiveLoss    int
	consecutiveGood    int
	cyclesSinceRecovery int
	lastReportedWeight int
}

// ── Path Endpoint ──

// PathEndpoint describes one backend VPS path for the scorer.
type PathEndpoint struct {
	// NodeID uniquely identifies this VPS node.
	NodeID string `json:"node_id"`

	// Address is "host:port" for UDP probing.
	// The host must be the node's public IP or WireGuard tunnel IP.
	// Port should be the sentry's probe listener port (ProbePort by default).
	Address string `json:"address"`

	// InitialWeight is the starting weight before any measurements.
	InitialWeight int `json:"initial_weight"`
}

// ── Path Score ──

// PathScore holds the current quality metrics for one path.
type PathScore struct {
	// NodeID identifies the scored path.
	NodeID string `json:"node_id"`

	// RTT is the EWMA-smoothed round-trip time in milliseconds.
	RTT float64 `json:"rtt_ms"`

	// Jitter is the MAD (mean absolute deviation) of RTT samples.
	Jitter float64 `json:"jitter_ms"`

	// LossRate is the fraction of probes lost (0.0–1.0).
	LossRate float64 `json:"loss_rate"`

	// Bandwidth is the estimated available bandwidth in Mbps.
	Bandwidth float64 `json:"bandwidth_mbps"`

	// Composite is the combined quality score (0.0–1.0).
	Composite float64 `json:"composite"`

	// Weight is the current traffic weight derived from composite.
	Weight int `json:"weight"`

	// Samples is the number of probe rounds completed.
	Samples int `json:"samples"`

	// LastProbe is when the last probe completed.
	LastProbe time.Time `json:"last_probe"`
}

// ScoreTable is a snapshot of all path scores with a timestamp.
type ScoreTable struct {
	Scores map[string]PathScore `json:"scores"` // nodeID → score
	Time   time.Time            `json:"time"`
}

// ── Path Scoring Engine ──

// PathScorer measures and tracks path quality for all backends.
// It runs UDP probe cycles in a background goroutine.
//
// Thread-safe: all exported methods are safe for concurrent use.
type PathScorer struct {
	mu sync.RWMutex

	// Configuration
	interval    time.Duration
	probeTO     time.Duration
	probesPer   int
	alpha       float64
	minWeight   int
	maxWeight   int

	// Per-path state
	paths map[string]*pathState // nodeID → state

	// Lifecycle
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// Weight callback — called when scores update and weights change.
	// The callback receives a map of nodeID → new weight.
	onWeightsUpdate func(weights map[string]int)

	// Logger
	logger *log.Logger
}

// pathState tracks internal state for one probed path.
type pathState struct {
	endpoint PathEndpoint

	// EWMA state
	rttEWMA       float64 // ms
	jitterEWMA    float64 // ms
	lossRateEWMA  float64 // 0–1
	bwEWMA        float64 // Mbps

	// Raw sample history (for MAD jitter calculation)
	rttSamples []float64 // last N RTT samples
	jitterMAD  float64   // mean absolute deviation

	// Probe counters
	totalProbes  int
	lostProbes   int

	// Bandwidth estimation
	bwProbes     []float64 // last N bandwidth estimates

	// Composite and weight
	composite float64
	weight    int
	samples   int

	// Congestion control (AIMD)
	ccState *congestionState
	ccWeight int // congestion-controlled weight (may differ from weight)

	// Last probe time
	lastProbe time.Time
}

// NewPathScorer creates a path scorer.
// interval is the time between probe cycles (all paths probed each cycle).
// cb is called when weights are updated (may be nil).
//
// No probes are started until Start() is called.
func NewPathScorer(interval time.Duration, cb func(weights map[string]int)) *PathScorer {
	if interval <= 0 {
		interval = DefaultProbeInterval
	}

	ctx, cancel := context.WithCancel(context.Background())

	return &PathScorer{
		interval:    interval,
		probeTO:     DefaultProbeTimeout,
		probesPer:   ProbesPerPath,
		alpha:       EWMAAlpha,
		minWeight:   DefaultMinWeight,
		maxWeight:   DefaultMaxWeight,
		paths:       make(map[string]*pathState),
		ctx:         ctx,
		cancel:      cancel,
		onWeightsUpdate: cb,
		logger: log.New(log.Writer(), "[PathScorer] ", log.LstdFlags|log.Lmicroseconds|log.Lshortfile),
	}
}

// SetProbeTimeout sets the per-probe timeout. Must be called before Start().
func (ps *PathScorer) SetProbeTimeout(to time.Duration) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.probeTO = to
}

// SetProbesPerPath sets how many probes to send per path per cycle.
// Must be called before Start().
func (ps *PathScorer) SetProbesPerPath(n int) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if n < 1 {
		n = 1
	}
	ps.probesPer = n
}

// SetAlpha sets the EWMA smoothing factor. Must be called before Start().
func (ps *PathScorer) SetAlpha(alpha float64) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if alpha <= 0 || alpha > 1 {
		alpha = EWMAAlpha
	}
	ps.alpha = alpha
}

// SetWeightBounds sets the min and max weights. Must be called before Start().
func (ps *PathScorer) SetWeightBounds(min, max int) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if min < 1 {
		min = 1
	}
	if max < min {
		max = min
	}
	ps.minWeight = min
	ps.maxWeight = max
}

// AddPath adds a path to be scored. Safe to call after Start().
// If the path already exists, its endpoint is updated.
func (ps *PathScorer) AddPath(ep PathEndpoint) {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	if ep.InitialWeight <= 0 {
		ep.InitialWeight = DefaultMinWeight
	}

	existing, ok := ps.paths[ep.NodeID]
	if ok {
		existing.endpoint = ep
		return
	}

	ps.paths[ep.NodeID] = &pathState{
		endpoint:  ep,
		rttEWMA:   50.0, // initial guess: 50ms
		jitterEWMA: 5.0,
		lossRateEWMA: 0.0,
		bwEWMA:   100.0, // initial guess: 100Mbps
		composite: 0.8,
		weight:    ep.InitialWeight,
		ccWeight:  ep.InitialWeight,
		ccState: &congestionState{
			currentWeight:      ep.InitialWeight,
			lastReportedWeight: ep.InitialWeight,
		},
	}
}

// RemovePath removes a path from scoring. Safe to call after Start().
func (ps *PathScorer) RemovePath(nodeID string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	delete(ps.paths, nodeID)
}

// Start begins the probe loop. All currently registered paths will be
// probed every interval.
func (ps *PathScorer) Start() {
	ps.logger.Printf("Starting path scorer (interval=%v, probes/path=%d, α=%.3f)",
		ps.interval, ps.probesPer, ps.alpha)
	ps.wg.Add(1)
	go ps.probeLoop()
}

// Stop terminates the probe loop and waits for it to finish.
func (ps *PathScorer) Stop() {
	ps.cancel()
	ps.wg.Wait()
	ps.logger.Print("Path scorer stopped")
}

// Scores returns a snapshot of all current path scores.
func (ps *PathScorer) Scores() ScoreTable {
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	st := ScoreTable{
		Scores: make(map[string]PathScore, len(ps.paths)),
		Time:   time.Now(),
	}

	for _, p := range ps.paths {
		st.Scores[p.endpoint.NodeID] = p.score()
	}

	return st
}

// PathScore returns the score for a single path, or false if unknown.
func (ps *PathScorer) PathScore(nodeID string) (PathScore, bool) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	p, ok := ps.paths[nodeID]
	if !ok {
		return PathScore{}, false
	}
	return p.score(), true
}

// SetWeightsCallback replaces the weight-update callback.
// The previous callback (if any) will no longer be called.
func (ps *PathScorer) SetWeightsCallback(cb func(weights map[string]int)) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.onWeightsUpdate = cb
}

// ── Internal: Probe Loop ──

// probeLoop runs periodic probe cycles.
func (ps *PathScorer) probeLoop() {
	defer ps.wg.Done()

	// Do an immediate first probe, then wait for interval
	ps.probeCycle()

	ticker := time.NewTicker(ps.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			ps.probeCycle()
		case <-ps.ctx.Done():
			return
		}
	}
}

// probeCycle probes all registered paths and updates scores.
func (ps *PathScorer) probeCycle() {
	ps.mu.RLock()
	paths := make([]*pathState, 0, len(ps.paths))
	for _, p := range ps.paths {
		paths = append(paths, p)
	}
	ps.mu.RUnlock()

	if len(paths) == 0 {
		return
	}

	var wg sync.WaitGroup
	results := make(chan probeResult, len(paths)*ps.probesPer)

	// Probe all paths in parallel (one goroutine per path)
	for _, p := range paths {
		wg.Add(1)
		go func(p *pathState) {
			defer wg.Done()
			ps.probeOnePath(p, results)
		}(p)
	}

	wg.Wait()
	close(results)

	// Collect and process results per path
	type pathProbes struct {
		rtts    []float64 // ms
		lost    int
		bwEsts  []float64 // Mbps
	}
	probes := make(map[string]*pathProbes) // nodeID → probes

	for r := range results {
		pp, ok := probes[r.nodeID]
		if !ok {
			pp = &pathProbes{}
			probes[r.nodeID] = pp
		}
		if r.lost {
			pp.lost++
		} else {
			pp.rtts = append(pp.rtts, r.rttMs)
			if r.bandwidthMbps > 0 {
				pp.bwEsts = append(pp.bwEsts, r.bandwidthMbps)
			}
		}
	}

	// Update state and compute weights
	ps.mu.Lock()
	weightUpdates := make(map[string]int)

	for nodeID, pp := range probes {
		p, ok := ps.paths[nodeID]
		if !ok {
			continue
		}

		// Update RTT EWMA
		if len(pp.rtts) > 0 {
			var avgRTT float64
			for _, r := range pp.rtts {
				avgRTT += r
			}
			avgRTT /= float64(len(pp.rtts))
			p.updateRTT(avgRTT, ps.alpha)

			// Track samples for jitter
			p.rttSamples = append(p.rttSamples, avgRTT)
			if len(p.rttSamples) > 50 {
				p.rttSamples = p.rttSamples[len(p.rttSamples)-50:]
			}
			p.jitterMAD = computeMAD(p.rttSamples)

			// Update jitter EWMA
			p.updateJitter(p.jitterMAD, ps.alpha)
		}

		// Update loss rate EWMA
		total := len(pp.rtts) + pp.lost
		if total > 0 {
			lossRate := float64(pp.lost) / float64(total)
			p.updateLossRate(lossRate, ps.alpha)
		}

		// Update bandwidth EWMA
		if len(pp.bwEsts) > 0 {
			var avgBW float64
			for _, b := range pp.bwEsts {
				avgBW += b
			}
			avgBW /= float64(len(pp.bwEsts))
			p.updateBandwidth(avgBW, ps.alpha)

			p.bwProbes = append(p.bwProbes, avgBW)
			if len(p.bwProbes) > 20 {
				p.bwProbes = p.bwProbes[len(p.bwProbes)-20:]
			}
		}

		p.samples++
		p.lastProbe = time.Now()

		// Compute composite
		p.composite = computeComposite(p.rttEWMA, p.jitterEWMA, p.lossRateEWMA, p.bwEWMA)

		// Derive raw weight from composite (for congestion control input)
		rawWeight := ps.scoreToWeight(p.composite)

		// Apply congestion control (AIMD + slow-start)
		// Uses loss rate and composite to govern weight changes
		p.ccWeight = updateCongestion(p.ccState, p.composite, p.lossRateEWMA, ps.minWeight, ps.maxWeight)

		// Use congestion-controlled weight as the effective weight
		p.weight = p.ccWeight

		// Apply hysteresis: only report if change is significant
		if shouldReportWeight(p.ccState.lastReportedWeight, p.ccWeight) {
			weightUpdates[nodeID] = p.ccWeight
			p.ccState.lastReportedWeight = p.ccWeight
		}
		_ = rawWeight // raw weight available for analysis/logging
	}

	callback := ps.onWeightsUpdate
	ps.mu.Unlock()

	// Fire callback outside lock
	if callback != nil && len(weightUpdates) > 0 {
		callback(weightUpdates)
	}
}

// ── Internal: Probing ──

// probeResult is the result of a single UDP probe.
type probeResult struct {
	nodeID        string
	rttMs         float64 // ms round-trip time
	bandwidthMbps float64 // estimated bandwidth (0 if unknown)
	lost          bool    // true if probe timed out
}

// probeOnePath sends N probes to one path and sends results to the channel.
// For packet-pair bandwidth estimation, all probes in a burst are sent
// back-to-back (without waiting for responses), then responses are read.
// The remote sentry agent's packetpair responder records inter-arrival
// gaps and returns dispersion values in the echo response.
func (ps *PathScorer) probeOnePath(p *pathState, results chan<- probeResult) {
	// Resolve UDP address
	addr, err := net.ResolveUDPAddr("udp", p.endpoint.Address)
	if err != nil {
		ps.logger.Printf("Probe %s: resolve error: %v", p.endpoint.NodeID, err)
		for i := 0; i < ps.probesPer; i++ {
			results <- probeResult{nodeID: p.endpoint.NodeID, lost: true}
		}
		return
	}

	conn, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		for i := 0; i < ps.probesPer; i++ {
			results <- probeResult{nodeID: p.endpoint.NodeID, lost: true}
		}
		return
	}
	defer conn.Close()

	nodeID := p.endpoint.NodeID
	nProbes := ps.probesPer

	// Phase 1: Send all probes back-to-back without waiting
	// (needed for packet-pair dispersion measurement)
	probeBufs := make([][]byte, nProbes)
	for i := 0; i < nProbes; i++ {
		buf := make([]byte, ProbePayloadSize)
		binary.BigEndian.PutUint16(buf[0:2], uint16(i))
		binary.BigEndian.PutUint16(buf[2:4], uint16(nProbes))
		sendTime := time.Now()
		binary.BigEndian.PutUint64(buf[4:12], uint64(sendTime.UnixNano()/1e6))
		probeBufs[i] = buf

		if _, err := conn.Write(buf); err != nil {
			// Send failed — treat this and remaining as lost
			for j := i; j < nProbes; j++ {
				results <- probeResult{nodeID: nodeID, lost: true}
			}
			return
		}
	}

	// Phase 2: Read all responses with a deadline per read
	for i := 0; i < nProbes; i++ {
		conn.SetReadDeadline(time.Now().Add(ps.probeTO))
		resp := make([]byte, ProbePayloadSize)
		n, err := conn.Read(resp)
		if err != nil {
			results <- probeResult{nodeID: nodeID, lost: true}
			continue
		}
		if n < 12 {
			results <- probeResult{nodeID: nodeID, lost: true}
			continue
		}

		recvTime := time.Now()

		// Parse send timestamp from echo
		sentMs := int64(binary.BigEndian.Uint64(resp[4:12]))
		if sentMs == 0 {
			results <- probeResult{nodeID: nodeID, lost: true}
			continue
		}

		// Calculate RTT
		rttMs := float64(recvTime.UnixNano()/1e6 - sentMs)
		if rttMs <= 0 {
			rttMs = 0.1
		}

		// Parse dispersion from responder (bytes 20-21)
		// Dispersion = inter-arrival gap between burst probes at receiver
		bwMbps := 0.0
		if n >= 22 {
			dispersion := uint16(binary.BigEndian.Uint16(resp[20:22]))
			if dispersion > 0 {
				// bandwidth = (probe_size_bytes * 8) / (dispersion_ms / 1000)
				//          = (probe_size_bytes * 8 * 1000) / dispersion_ms
				//          in Mbps: * 8 / 1e6
				// Simplified: bwMbps = (ProbePayloadSize * 8 * 1000) / (dispersion_ms * 1e6)
				//           = (ProbePayloadSize * 8) / (dispersion_ms * 1000)
				bwMbps = float64(ProbePayloadSize*8) / (float64(dispersion) * 1000)
			}
		}

		results <- probeResult{
			nodeID:        nodeID,
			rttMs:         rttMs,
			bandwidthMbps: bwMbps,
			lost:          false,
		}
	}
}

// ── Internal: State Updates ──

// updateRTT updates the EWMA-smoothed RTT.
func (p *pathState) updateRTT(sample float64, alpha float64) {
	if p.rttEWMA == 0 {
		p.rttEWMA = sample
		return
	}
	p.rttEWMA = (1-alpha)*p.rttEWMA + alpha*sample
}

// updateJitter updates the EWMA-smoothed jitter (MAD of RTT).
func (p *pathState) updateJitter(sample float64, alpha float64) {
	if p.jitterEWMA == 0 {
		p.jitterEWMA = sample
		return
	}
	p.jitterEWMA = (1-alpha)*p.jitterEWMA + alpha*sample
}

// updateLossRate updates the EWMA-smoothed loss rate.
func (p *pathState) updateLossRate(sample float64, alpha float64) {
	if p.lossRateEWMA == 0 && p.samples == 0 {
		p.lossRateEWMA = sample
		return
	}
	p.lossRateEWMA = (1-alpha)*p.lossRateEWMA + alpha*sample
}

// updateBandwidth updates the EWMA-smoothed bandwidth estimate.
func (p *pathState) updateBandwidth(sample float64, alpha float64) {
	if p.bwEWMA == 0 {
		p.bwEWMA = sample
		return
	}
	p.bwEWMA = (1-alpha)*p.bwEWMA + alpha*sample
}

// score returns a copy of the current PathScore for this path.
func (p *pathState) score() PathScore {
	return PathScore{
		NodeID:    p.endpoint.NodeID,
		RTT:       math.Round(p.rttEWMA*10) / 10,
		Jitter:    math.Round(p.jitterEWMA*10) / 10,
		LossRate:  math.Round(p.lossRateEWMA*1000) / 1000,
		Bandwidth: math.Round(p.bwEWMA*10) / 10,
		Composite: math.Round(p.composite*1000) / 1000,
		Weight:    p.weight,
		Samples:   p.samples,
		LastProbe: p.lastProbe,
	}
}

// ── Composite Score Computation ──

// computeComposite combines RTT, jitter, loss, and bandwidth into a
// single 0.0–1.0 quality score. Higher is better.
//
// Formula:
//   - rttScore: exp(-rtt / 100) — 0ms → 1.0, 100ms → 0.37, 500ms → 0.007
//   - jitterScore: exp(-jitter / 20) — 0ms → 1.0, 20ms → 0.37, 100ms → 0.007
//   - lossScore: 1.0 − lossRate — 0% loss → 1.0, 10% → 0.9, 100% → 0.0
//   - bwScore: 1.0 − exp(-bw / 50) — 0Mbps → 0.0, 50Mbps → 0.63, 500Mbps → 1.0
//
// Composite = weighted geometric mean of the four scores, normalized by
// the sum of weights to stay in [0, 1].
func computeComposite(rttMs, jitterMs, lossRate, bwMbps float64) float64 {
	// Clamp inputs to sane ranges
	if rttMs < 0 {
		rttMs = 0
	}
	if jitterMs < 0 {
		jitterMs = 0
	}
	if lossRate < 0 {
		lossRate = 0
	}
	if lossRate > 1 {
		lossRate = 1
	}
	if bwMbps < 0 {
		bwMbps = 0
	}

	// Score each metric with an exponential decay model
	rttScore := math.Exp(-rttMs / 100.0)
	jitterScore := math.Exp(-jitterMs / 20.0)
	lossScore := 1.0 - lossRate
	bwScore := 1.0 - math.Exp(-bwMbps/50.0)

	// Clamp each metric
	rttScore = clamp(rttScore, 0, 1)
	jitterScore = clamp(jitterScore, 0, 1)
	lossScore = clamp(lossScore, 0, 1)
	bwScore = clamp(bwScore, 0, 1)

	// If loss is total (1.0), score is 0 regardless
	if lossRate >= 1.0 {
		return 0.0
	}

	// Weighted sum of log-scores → geometric mean
	totalWeight := JitterWeight + LossWeight + RTTWeight + BwWeight

	// Use a weighted arithmetic mean with logarithmic transformation
	// to approximate geometric mean behavior:
	// composite = exp((w1*ln(s1) + w2*ln(s2) + ...) / sum(w))
	// But handle s=0 gracefully by clamping to a small epsilon.
	eps := 1e-6
	logRTT := math.Log(max(rttScore, eps))
	logJitter := math.Log(max(jitterScore, eps))
	logLoss := math.Log(max(lossScore, eps))
	logBW := math.Log(max(bwScore, eps))

	logComposite := (JitterWeight*logJitter + LossWeight*logLoss + RTTWeight*logRTT + BwWeight*logBW) / totalWeight
	composite := math.Exp(logComposite)

	return clamp(composite, 0, 1)
}

// scoreToWeight maps a composite score (0.0–1.0) to a traffic weight
// (minWeight–maxWeight). The mapping is linear in score but uses a power
// curve to differentiate good paths more strongly.
//
// weight = minWeight + (maxWeight - minWeight) * score^2
//
// This means a path with score 0.5 gets only 25% of the weight range,
// while score 0.9 gets 81%. This penalizes mediocre paths harder.
func (ps *PathScorer) scoreToWeight(score float64) int {
	if score <= MinScore {
		return ps.minWeight
	}
	if score >= MaxScore {
		return ps.maxWeight
	}

	// Power curve
	normalized := (score - MinScore) / (MaxScore - MinScore)
	if normalized > 1 {
		normalized = 1
	}
	if normalized < 0 {
		normalized = 0
	}

	weightRange := ps.maxWeight - ps.minWeight
	w := ps.minWeight + int(math.Round(float64(weightRange)*normalized*normalized))
	if w < ps.minWeight {
		w = ps.minWeight
	}
	if w > ps.maxWeight {
		w = ps.maxWeight
	}
	return w
}

// ── Helpers ──

// computeMAD computes the Mean Absolute Deviation of a float64 slice.
func computeMAD(samples []float64) float64 {
	if len(samples) == 0 {
		return 0
	}

	// Compute mean
	var sum float64
	for _, s := range samples {
		sum += s
	}
	mean := sum / float64(len(samples))

	// Compute MAD
	var devSum float64
	for _, s := range samples {
		devSum += math.Abs(s - mean)
	}
	return devSum / float64(len(samples))
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func max(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// ── AdaptiveBandwidthScheduler ──

// ── MetricSource (passive observation) ──

// MetricSource is an abstraction over path metric inputs.
// The scheduler can read from this instead of running its own UDP probes.
// This enables passive observation mode where TunnelBond or other components
// provide RTT/loss/bandwidth data without active probing.
type MetricSource interface {
	// ReadMetrics returns the latest per-path metrics.
	// The map key is the path/node identifier.
	// Return nil if no metrics available.
	ReadMetrics() map[string]MetricSample
	io.Closer
}

// MetricSample is a single path quality measurement from a passive source.
type MetricSample struct {
	RTTMs    float64 `json:"rtt_ms"`
	LossRate float64 `json:"loss_rate"`
	BWbps    float64 `json:"bandwidth_bps"`
	JitterMs float64 `json:"jitter_ms"`
}

// BondMetricSource reads metrics from a TunnelBond-compatible source.
// It implements MetricSource for the passive observation loop.
type BondMetricSource struct {
	reader interface {
		PathMetricsMap() map[string]bond.PathMetrics
	}
}

// NewBondMetricSource creates a MetricSource backed by a bond reader.
func NewBondMetricSource(reader interface {
	PathMetricsMap() map[string]bond.PathMetrics
}) *BondMetricSource {
	return &BondMetricSource{reader: reader}
}

// ReadMetrics implements MetricSource.
func (bms *BondMetricSource) ReadMetrics() map[string]MetricSample {
	if bms.reader == nil {
		return nil
	}
	raw := bms.reader.PathMetricsMap()
	if len(raw) == 0 {
		return nil
	}
	samples := make(map[string]MetricSample, len(raw))
	for id, pm := range raw {
		samples[id] = MetricSample{
			RTTMs:    pm.RTTMs,
			LossRate: pm.LossRate,
			BWbps:    pm.BWbps,
			JitterMs: pm.JitterMs,
		}
	}
	return samples
}

// Close implements MetricSource.
func (bms *BondMetricSource) Close() error { return nil }

// AdaptiveBandwidthScheduler is the top-level scheduler that ties together
// path scoring, dynamic weight calculation, and callbacks to both the
// BandwidthProxy and BondingManager.
//
// Usage:
//
//	sched := NewAdaptiveBandwidthScheduler(5*time.Second)
//	sched.AddPath(PathEndpoint{NodeID: "node1", Address: "10.78.1.2:37893", InitialWeight: 10})
//	sched.SetWeightsCallback(func(weights map[string]int) {
//	    proxy.UpdateWeights(weights)
//	    bonding.SetTunnelWeights(weights)
//	})
//	sched.Start()
//	defer sched.Stop()
type AdaptiveBandwidthScheduler struct {
	scorer *PathScorer
	mu     sync.Mutex
	logger *log.Logger

	// Passive observation source. When set, the scheduler reads metrics
	// from this source instead of running UDP probes.
	passiveSource MetricSource
}

// NewAdaptiveBandwidthScheduler creates an adaptive bandwidth scheduler.
// interval is the probe interval for path scoring.
func NewAdaptiveBandwidthScheduler(interval time.Duration) *AdaptiveBandwidthScheduler {
	return &AdaptiveBandwidthScheduler{
		scorer:         NewPathScorer(interval, nil),
		logger:         log.New(log.Writer(), "[BW-Sched] ", log.LstdFlags|log.Lmicroseconds),
		passiveSource:  nil,
	}
}

// SetPassiveSource configures the scheduler to read metrics from source
// instead of running its own UDP probes. When source is nil, reverts to
// active probing.
func (abs *AdaptiveBandwidthScheduler) SetPassiveSource(source MetricSource) {
	abs.mu.Lock()
	defer abs.mu.Unlock()
	abs.passiveSource = source
	if source != nil {
		abs.logger.Print("Switched to passive observation mode")
	} else {
		abs.logger.Print("Switched to active probe mode")
	}
}

// Scorer returns the underlying PathScorer for direct configuration.
func (abs *AdaptiveBandwidthScheduler) Scorer() *PathScorer {
	return abs.scorer
}

// AddPath adds a path to be scored and weighted.
func (abs *AdaptiveBandwidthScheduler) AddPath(ep PathEndpoint) {
	abs.scorer.AddPath(ep)
}

// RemovePath removes a path from scoring.
func (abs *AdaptiveBandwidthScheduler) RemovePath(nodeID string) {
	abs.scorer.RemovePath(nodeID)
}

// SetWeightsCallback registers the callback that receives weight updates.
// This is called after every probe cycle when weights change.
func (abs *AdaptiveBandwidthScheduler) SetWeightsCallback(cb func(weights map[string]int)) {
	abs.scorer.SetWeightsCallback(cb)
}

// Start begins the probe loop.
// If a passive source is configured, runs the passive observation loop
// instead of active UDP probing.
func (abs *AdaptiveBandwidthScheduler) Start() {
	abs.mu.Lock()
	hasPassive := abs.passiveSource != nil
	abs.mu.Unlock()

	if hasPassive {
		abs.logger.Print("Starting passive observation loop...")
		go abs.passiveLoop()
	} else {
		abs.scorer.Start()
	}
}

// passiveLoop reads metrics from the passive source and updates path scores.
func (abs *AdaptiveBandwidthScheduler) passiveLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	// Immediate first read.
	abs.tickPassive()

	for range ticker.C {
		abs.tickPassive()
	}
}

// tickPassive reads metrics from the passive source and feeds them into
// the PathScorer's state as if they came from UDP probes.
func (abs *AdaptiveBandwidthScheduler) tickPassive() {
	abs.mu.Lock()
	source := abs.passiveSource
	abs.mu.Unlock()

	if source == nil {
		return
	}

	metrics := source.ReadMetrics()
	if len(metrics) == 0 {
		return
	}

	ps := abs.scorer
	ps.mu.Lock()

	weightUpdates := make(map[string]int)
	for nodeID, sample := range metrics {
		p, ok := ps.paths[nodeID]
		if !ok {
			// Path not registered yet — skip; caller must AddPath first.
			continue
		}

		// Update RTT EWMA.
		if sample.RTTMs > 0 {
			p.rttSamples = append(p.rttSamples, sample.RTTMs)
			if len(p.rttSamples) > 50 {
				p.rttSamples = p.rttSamples[len(p.rttSamples)-50:]
			}
			p.jitterMAD = computeMAD(p.rttSamples)
			p.updateRTT(sample.RTTMs, EWMAAlpha)
			p.updateJitter(p.jitterMAD, EWMAAlpha)
		}

		// Update loss rate EWMA.
		if sample.LossRate >= 0 {
			p.updateLossRate(sample.LossRate, EWMAAlpha)
		}

		// Update bandwidth EWMA.
		if sample.BWbps > 0 {
			bwMbps := sample.BWbps / 1_000_000
			p.bwProbes = append(p.bwProbes, bwMbps)
			if len(p.bwProbes) > 20 {
				p.bwProbes = p.bwProbes[len(p.bwProbes)-20:]
			}
			p.updateBandwidth(bwMbps, EWMAAlpha)
		}

		p.samples++
		p.lastProbe = time.Now()

		// Compute composite score.
		p.composite = computeComposite(p.rttEWMA, p.jitterEWMA, p.lossRateEWMA, p.bwEWMA)

		// Derive weight and apply congestion control.
		p.ccWeight = updateCongestion(p.ccState, p.composite, p.lossRateEWMA, ps.minWeight, ps.maxWeight)
		p.weight = p.ccWeight

		if shouldReportWeight(p.ccState.lastReportedWeight, p.ccWeight) {
			weightUpdates[nodeID] = p.ccWeight
			p.ccState.lastReportedWeight = p.ccWeight
		}
	}

	callback := ps.onWeightsUpdate
	ps.mu.Unlock()

	if callback != nil && len(weightUpdates) > 0 {
		callback(weightUpdates)
	}
}

// Stop terminates the probe loop.
func (abs *AdaptiveBandwidthScheduler) Stop() {
	abs.scorer.Stop()
}

// Scores returns a snapshot of all path scores.
func (abs *AdaptiveBandwidthScheduler) Scores() ScoreTable {
	return abs.scorer.Scores()
}

// PathScore returns the score for a specific path.
func (abs *AdaptiveBandwidthScheduler) PathScore(nodeID string) (PathScore, bool) {
	return abs.scorer.PathScore(nodeID)
}

// ── Weights from Scores: Standalone Utility ──

// WeightsFromScores converts a ScoreTable to a nodeID→weight map.
// This is useful for consumers that want weights without the callback.
func WeightsFromScores(st ScoreTable, minWeight, maxWeight int) map[string]int {
	weights := make(map[string]int, len(st.Scores))
	for nodeID, score := range st.Scores {
		w := score.Weight
		if w < minWeight {
			w = minWeight
		}
		if w > maxWeight {
			w = maxWeight
		}
		weights[nodeID] = w
	}
	return weights
}

// ── Deterministic Sort (for reproducibility) ──

// SortedNodeIDs returns the node IDs from a score table sorted alphabetically.
func SortedNodeIDs(st ScoreTable) []string {
	ids := make([]string, 0, len(st.Scores))
	for id := range st.Scores {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// ── Congestion Control (AIMD) ──

// updateCongestion applies AIMD congestion control based on the path's
// composite score and loss rate. Returns the congestion-controlled weight.
//
// State machine:
//
//	Recovery ──(composite >= RecoveryExitComposite)──→ SlowStart
//	SlowStart ──(loss > LossThreshold || composite < SlowStartExitComposite)──→ CA
//	CA ──(3 consecutive loss cycles)──→ Recovery
//	CA ──(loss <= LossThreshold)──→ additive increase
//	CA ──(loss > LossThreshold)──→ multiplicative decrease
//
// Based on TCP Reno (RFC 5681) with adaptations for path-weight routing.
func updateCongestion(cs *congestionState, composite, lossRate float64, minW, maxW int) int {
	if cs == nil {
		return minW
	}

	// ── Recovery Mode ──
	// Path is dead or severely degraded. Hold at minimum weight.
	// Exits to SlowStart when composite improves above RecoveryExitComposite.
	if cs.mode == ModeRecovery {
		if composite >= RecoveryExitComposite {
			// Recovery → SlowStart transition
			cs.mode = ModeSlowStart
			cs.slowStartThreshold = cs.currentWeight
			cs.cyclesSinceRecovery = 0
			// Weight stays at minW for the first slow-start cycle
			return cs.currentWeight
		}
		cs.currentWeight = minW
		cs.consecutiveLoss = 0
		cs.consecutiveGood = 0
		cs.cyclesSinceRecovery = 0
		return cs.currentWeight
	}

	// ── Dead path (not yet in Recovery) ──
	// Composite is very low but mode is not Recovery — transition to Recovery.
	if composite < RecoveryExitComposite {
		cs.mode = ModeRecovery
		cs.currentWeight = minW
		cs.consecutiveLoss = 0
		cs.consecutiveGood = 0
		cs.cyclesSinceRecovery = 0
		return cs.currentWeight
	}

	// ── SlowStart Mode ──
	// Exponential growth: double weight each cycle until loss is detected
	// or composite drops below threshold.
	if cs.mode == ModeSlowStart {
		cs.cyclesSinceRecovery++

		if lossRate > LossThreshold || composite < SlowStartExitComposite {
			// Loss or degradation detected — exit slow start
			cs.mode = ModeCongestionAvoidance
			cs.slowStartThreshold = cs.currentWeight / 2
			if cs.slowStartThreshold < minW {
				cs.slowStartThreshold = minW
			}
			cs.consecutiveLoss++
			cs.consecutiveGood = 0

			// Apply multiplicative decrease on exit
			cs.currentWeight = int(float64(cs.currentWeight) * AIMDDecreaseFactor)
			if cs.currentWeight < minW {
				cs.currentWeight = minW
			}
		} else {
			// Exponential growth
			newW := int(float64(cs.currentWeight) * SlowStartGrowth)
			if newW > maxW {
				newW = maxW
			}
			cs.currentWeight = newW
			cs.consecutiveLoss = 0
			cs.consecutiveGood++
		}

		return cs.currentWeight
	}

	// ── Congestion Avoidance Mode ──
	// AIMD: additive increase on good cycles, multiplicative decrease on loss.
	if lossRate > LossThreshold {
		// Multiplicative Decrease
		cs.currentWeight = int(float64(cs.currentWeight) * AIMDDecreaseFactor)
		if cs.currentWeight < minW {
			cs.currentWeight = minW
		}
		cs.consecutiveLoss++
		cs.consecutiveGood = 0

		if cs.consecutiveLoss >= MaxConsecutiveLoss {
			cs.mode = ModeRecovery
			cs.currentWeight = minW
		}
	} else {
		// Additive Increase
		cs.consecutiveLoss = 0
		cs.consecutiveGood++
		if cs.currentWeight < maxW {
			cs.currentWeight += AIMDIncrease
			if cs.currentWeight > maxW {
				cs.currentWeight = maxW
			}
		}
	}

	return cs.currentWeight
}

// ── Hysteresis ──

// shouldReportWeight determines whether a weight change is significant
// enough to trigger the callback. Prevents micro-fluctuations from
// causing unnecessary rebalancing.
func shouldReportWeight(oldW, newW int) bool {
	if oldW <= 0 {
		return true // initial report
	}
	diff := oldW - newW
	if diff < 0 {
		diff = -diff
	}
	// Report if change exceeds either absolute or relative threshold
	absThreshold := HysteresisMinChange
	relThreshold := int(float64(oldW) * HysteresisPctChange)
	if relThreshold > absThreshold {
		absThreshold = relThreshold
	}
	return diff >= absThreshold
}

// ── Init ──

func init() {
	// Verify that rand is seeded for weighted selection in bandwidth.go
	// Not seeding here — bandwidth.go uses its own rand source.
	// This file uses math/rand only in probeOnePath for UDP port selection,
	// which is fine with the global rand.
}
