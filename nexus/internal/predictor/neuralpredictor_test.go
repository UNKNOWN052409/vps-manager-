package predictor

import (
	"testing"
)

func TestHoltWintersBasic(t *testing.T) {
	m := NewHoltWintersModel(HoltWintersConfig{
		Alpha:       0.3,
		Beta:        0.1,
		Gamma:       0.1,
		Period:      4,
		SeedPeriods: 2,
	})

	// Feed 2 periods of data
	for i := 0; i < 8; i++ {
		m.Observe(100.0)
	}

	if !m.IsTrained() {
		t.Fatal("model should be trained after seed periods")
	}

	pred := m.Predict(1)
	if pred <= 0 {
		t.Errorf("expected positive prediction, got %.2f", pred)
	}
}

func TestHoltWintersTrend(t *testing.T) {
	m := NewHoltWintersModel(HoltWintersConfig{
		Alpha:       0.5,
		Beta:        0.3,
		Gamma:       0.1,
		Period:      3,
		SeedPeriods: 2,
	})

	// Increasing trend
	for i := 0; i < 9; i++ {
		m.Observe(float64(50 + i*10))
	}

	// Predict next step — should be at least trending upward
	pred := m.Predict(1)
	if pred < 100 {
		t.Errorf("expected prediction around 130+, got %.1f", pred)
	}

	// 3 steps ahead should show continued trend
	pred3 := m.Predict(3)
	if pred3 < pred {
		t.Errorf("expected pred(3) > pred(1): %.1f vs %.1f", pred3, pred)
	}
}

func TestHoltWintersSeasonality(t *testing.T) {
	m := NewHoltWintersModel(HoltWintersConfig{
		Alpha:       0.3,
		Beta:        0.05,
		Gamma:       0.3,
		Period:      4, // every 4 observations
		SeedPeriods: 3,
	})

	// Daily pattern: 100, 200, 100, 50 repeating
	pattern := []float64{100, 200, 100, 50}
	for cycle := 0; cycle < 3; cycle++ {
		for _, v := range pattern {
			m.Observe(v)
		}
	}

	if !m.IsTrained() {
		t.Fatal("should be trained")
	}

	// Next observation should be close to 100
	pred := m.Predict(1)
	if pred < 50 || pred > 250 {
		t.Errorf("expected pred ~100, got %.1f", pred)
	}
}

func TestHoltWintersRMSE(t *testing.T) {
	m := NewHoltWintersModel(HoltWintersConfig{
		Alpha:       0.5,
		Beta:        0.1,
		Gamma:       0.1,
		Period:      4,
		SeedPeriods: 2,
	})

	for i := 0; i < 12; i++ {
		m.Observe(100.0)
	}

	rmse := m.RMSE()
	if rmse < 0 {
		t.Errorf("RMSE should be non-negative, got %.2f", rmse)
	}

	mape := m.MAPE()
	if mape < 0 {
		t.Errorf("MAPE should be non-negative, got %.2f", mape)
	}
}

func TestAnomalyDetector(t *testing.T) {
	d := NewAnomalyDetector(10, 3.0)

	// Establish baseline
	for i := 0; i < 10; i++ {
		score := d.Score(100.0)
		if score > 1.0 && i > 2 {
			t.Errorf("false anomaly at step %d: score=%.2f", i, score)
		}
	}

	// Extreme value
	score := d.Score(1000.0)
	if score < 1.0 {
		t.Errorf("expected anomaly score > 1.0, got %.2f", score)
	}
}

func TestAnomalyDetectorThreshold(t *testing.T) {
	d := NewAnomalyDetector(10, 2.0)

	for i := 0; i < 10; i++ {
		d.Score(50.0 + float64(i%3)) // small noise
	}

	// Slight deviation
	score := d.Score(55.0)
	if score > 3.0 {
		t.Errorf("small deviation gave high anomaly score: %.2f", score)
	}

	// Large deviation
	score = d.Score(200.0)
	if score < 1.0 {
		t.Errorf("expected anomaly for large deviation: %.2f", score)
	}
}

func TestEnsemblePredictor(t *testing.T) {
	configs := []HoltWintersConfig{
		{Alpha: 0.3, Beta: 0.1, Gamma: 0.1, Period: 4, SeedPeriods: 2},
		{Alpha: 0.5, Beta: 0.2, Gamma: 0.05, Period: 4, SeedPeriods: 2},
		{Alpha: 0.1, Beta: 0.05, Gamma: 0.2, Period: 4, SeedPeriods: 2},
	}

	ep := NewEnsemblePredictor(configs)

	for i := 0; i < 12; i++ {
		ep.Observe(100.0)
	}

	pred := ep.Predict(1)
	if pred <= 0 {
		t.Errorf("expected positive prediction, got %.2f", pred)
	}

	// Update weights should not panic
	ep.UpdateWeights()

	pred2 := ep.Predict(1)
	if pred2 <= 0 {
		t.Errorf("expected positive prediction after weight update, got %.2f", pred2)
	}
}

func TestPercentile(t *testing.T) {
	data := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}

	p50 := percentile(data, 0.5)
	if p50 < 4.5 || p50 > 6.5 {
		t.Errorf("expected median ~5.5, got %.1f", p50)
	}

	p0 := percentile(data, 0)
	if p0 != 1 {
		t.Errorf("expected min 1, got %.0f", p0)
	}

	p100 := percentile(data, 1)
	if p100 != 10 {
		t.Errorf("expected max 10, got %.0f", p100)
	}
}

func TestQuickSort(t *testing.T) {
	data := []float64{5, 3, 1, 4, 2}
	quickSort(data)

	for i := 0; i < len(data)-1; i++ {
		if data[i] > data[i+1] {
			t.Errorf("not sorted: %v", data)
			break
		}
	}
	if data[0] != 1 || data[4] != 5 {
		t.Errorf("expected [1 2 3 4 5], got %v", data)
	}
}

func TestMultipleHorizons(t *testing.T) {
	m := NewHoltWintersModel(HoltWintersConfig{
		Alpha:       0.3,
		Beta:        0.1,
		Gamma:       0.1,
		Period:      4,
		SeedPeriods: 2,
	})

	for i := 0; i < 10; i++ {
		m.Observe(100.0)
	}

	// Predict 5 steps ahead
	for steps := 1; steps <= 5; steps++ {
		p := m.Predict(steps)
		if p <= 0 {
			t.Errorf("steps=%d: prediction should be positive, got %.2f", steps, p)
		}
	}
}

func TestConcurrentPredictorAccess(t *testing.T) {
	m := NewHoltWintersModel(DefaultHoltWintersConfig())

	done := make(chan bool, 20)
	for i := 0; i < 10; i++ {
		go func(n int) {
			m.Observe(float64(n * 10))
			done <- true
		}(i)
	}
	for i := 0; i < 10; i++ {
		go func() {
			m.Predict(1)
			m.RMSE()
			m.MAPE()
			done <- true
		}()
	}
	for i := 0; i < 20; i++ {
		<-done
	}
}
