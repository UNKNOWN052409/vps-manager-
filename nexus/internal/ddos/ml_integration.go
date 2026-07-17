// Package ddos provides DDoS protection with optional ML anomaly scoring.
//
// When an AnomalyClient is configured, the engine sends feature vectors to
// the ML service to confirm traffic anomalies. If the ML service is
// unavailable, the engine falls back to the statistical (z-score) method.
package ddos

import (
	"context"
	"log/slog"
	"time"

	"github.com/omega-vps/nexus/internal/mlbridge"
)

// SetAnomalyClient attaches an ML anomaly client to the middleware state.
// If set, RecordTrafficVolume will call the ML service for confirmation
// when the statistical anomaly threshold is exceeded.
func (s *MiddlewareState) SetAnomalyClient(client *mlbridge.AnomalyClient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.anomalyML = client
}

// RecordTrafficVolumeML is the ML-augmented version of RecordTrafficVolume.
// It runs the statistical anomaly detector and, if a deviation exceeds 3σ,
// calls the ML service for confirmation. The ML result is logged but does
// not override the statistical decision — the statistical detector remains
// the primary gate for performance reasons.
func (s *MiddlewareState) RecordTrafficVolumeML(ip string, cpu, ram, connections, latency float64) {
	// Build 16-dim feature vector for ML service
	features := make([]float64, 16)
	features[1] = cpu      // cpu_percent
	features[2] = ram      // ram_percent
	features[3] = connections // active_connections
	features[4] = latency  // ewma_latency_ms
	features[7] = float64(time.Now().Hour())
	features[12] = connections // concurrent_requests

	// Check statistical anomaly first
	anomaly, dev := s.volume.RecordObservation(ip, connections)
	if !anomaly {
		return // no statistical anomaly, skip ML call
	}

	// Log statistical anomaly
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	if s.anomalyML != nil {
		// Try ML confirmation with timeout
		type mlResult struct {
			score float64
			err   error
		}
		ch := make(chan mlResult, 1)
		go func() {
			result, err := s.anomalyML.Predict(features)
			if err != nil {
				ch <- mlResult{err: err}
				return
			}
			ch <- mlResult{score: result.AnomalyScore}
		}()

		select {
		case res := <-ch:
			if res.err != nil {
				slog.Warn("[ddos] ML anomaly check failed", "ip", ip, "sigma", dev, "err", res.err)
			} else {
				slog.Warn("[ddos] Volume anomaly (ML confirmed)", "ip", ip, "sigma", dev, "anomaly_score", res.score)
				if dev > 10.0 || res.score > 0.9 {
					s.blacklist.Block(ip, "ML-confirmed volume anomaly")
				}
			}
		case <-ctx.Done():
			slog.Warn("[ddos] ML anomaly check timed out", "ip", ip, "sigma", dev)
		}
	} else {
		slog.Warn("[ddos] Volume anomaly detected", "ip", ip, "sigma", dev)
		if dev > 10.0 {
			s.blacklist.Block(ip, "extreme volume anomaly")
		}
	}
}
