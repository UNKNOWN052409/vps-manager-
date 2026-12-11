package ddos

import (
	"fmt"
	"testing"
)

func TestVolumeDecreasesCannotBecomeFloodAnomaliesProperty(t *testing.T) {
	for _, baseline := range []float64{32, 256, 4096, 1 << 20} {
		for _, count := range []int{1, 3, 10, 64} {
			t.Run(fmt.Sprintf("baseline_%g_samples_%d", baseline, count), func(t *testing.T) {
				d := NewVolumeAnomalyDetector(3, 0.3)
				for i := 0; i < count; i++ {
					d.RecordObservation("client", baseline)
				}
				for _, fraction := range []float64{0.75, 0.5, 0.25, 0.01, 0} {
					anomaly, deviation := d.RecordObservation("client", baseline*fraction)
					if anomaly || deviation != 0 {
						t.Fatalf("decreasing volume %g classified as flood: anomaly=%v deviation=%g", baseline*fraction, anomaly, deviation)
					}
				}
			})
		}
	}
}

func TestVolumeDecreaseDoesNotBlacklistFollowingRequests(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxRequestRate = 10000
	cfg.RateLimitRate = 10000
	cfg.RateLimitBurst = 10000
	s := NewMiddlewareState(cfg)
	s.Start()
	defer s.Stop()
	for _, volume := range []float64{256, 256, 256, 173, 173, 129} {
		s.RecordTrafficVolume("client", volume)
		result, lease := s.BeginRequest("client")
		lease.Release()
		if result.Action != ActionAllow {
			t.Fatalf("volume decrease %g denied following request: %s (%s)", volume, result.Action, result.Reason)
		}
	}
	if s.Metrics().Anomalies != 0 || s.blacklist.IsBlocked("client") {
		t.Fatal("decreasing traffic accumulated a flood anomaly or blacklist")
	}
}

func TestExtremeVolumeIncreaseStillBlacklistsOnlyOffendingIP(t *testing.T) {
	s := NewMiddlewareState(DefaultConfig())
	s.Start()
	defer s.Stop()
	for i := 0; i < 10; i++ {
		s.RecordTrafficVolume("attacker", 100)
	}
	s.RecordTrafficVolume("attacker", 500)
	if !s.blacklist.IsBlocked("attacker") || s.Metrics().Anomalies != 1 {
		t.Fatal("extreme upward spike lost its blacklist protection")
	}
	result, lease := s.BeginRequest("neighbor")
	lease.Release()
	if result.Action != ActionAllow {
		t.Fatalf("unrelated IP denied after another client's spike: %s", result.Action)
	}
}
