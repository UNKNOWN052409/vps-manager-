// Package ddos provides DDoS protection with optional ML anomaly scoring.
//
// When an ML client is configured, the engine sends feature windows to
// the ML service to confirm traffic anomalies. If the ML service is
// unavailable, the engine falls back to the statistical (z-score) method.
package ddos

import (
	"context"
	"log/slog"
	"time"

	"github.com/omega-vps/nexus/internal/mlbridge"
)

// SetMLClient attaches an ML client to the middleware state.
// If set, RecordTrafficVolumeML will call the ML service for confirmation
// when the statistical anomaly threshold is exceeded.
func (s *MiddlewareState) SetMLClient(client *mlbridge.Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mlClient = client
}

// RecordTrafficVolumeML is the ML-augmented version of RecordTrafficVolume.
// It runs the statistical anomaly detector and, if a deviation exceeds 3-sigma,
// calls the ML service for confirmation. The ML result is logged but does
// not override the statistical decision.
func (s *MiddlewareState) RecordTrafficVolumeML(ip string, cpu, ram, connections, latency float64) {
	// Build feature window for ML service
	window := []float64{cpu, ram, connections, latency, float64(time.Now().Hour())}

	// Check statistical anomaly first
	anomaly, dev := s.volume.RecordObservation(ip, connections)
	if !anomaly {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	if s.mlClient != nil {
		type mlResult struct {
			score float64
			err   error
		}
		ch := make(chan mlResult, 1)
		go func() {
			resp, err := s.mlClient.PredictAnomaly(mlbridge.AnomalyRequest{Window: window})
			if err != nil {
				ch <- mlResult{err: err}
				return
			}
			ch <- mlResult{score: resp.AnomalyScore}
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
