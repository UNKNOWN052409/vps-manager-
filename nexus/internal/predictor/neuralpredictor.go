package predictor

import (
	"math"
	"sync"
)

// ── Holt-Winters Exponential Smoothing ──────────────────────────────────────
//
// Upgrades the predictor from simple EWMA (level-only) to Holt-Winters
// which captures:
//   - Level (baseline): α parameter
//   - Trend (slope):   β parameter
//   - Seasonality:     γ parameter with period length
//
// This is the "ceiling upgrade" for time-series prediction — it matches
// statistical forecast models (like Prophet's simpler cousin) without needing
// a full deep learning stack.

// HoltWintersConfig configures the Holt-Winters model.
type HoltWintersConfig struct {
	Alpha       float64 // level smoothing (0-1), default 0.3
	Beta        float64 // trend smoothing (0-1), default 0.1
	Gamma       float64 // seasonality smoothing (0-1), default 0.1
	Period      int     // seasonal period (e.g., 24 for hourly data with daily cycle)
	SeedPeriods int     // periods to collect before making predictions
}

// DefaultHoltWintersConfig returns defaults for traffic prediction.
func DefaultHoltWintersConfig() HoltWintersConfig {
	return HoltWintersConfig{
		Alpha:       0.3,
		Beta:        0.1,
		Gamma:       0.1,
		Period:      24, // daily cycle for hourly data
		SeedPeriods: 2,
	}
}

// HoltWintersModel implements triple exponential smoothing.
type HoltWintersModel struct {
	mu sync.Mutex

	cfg HoltWintersConfig

	// State
	level      float64
	trend      float64
	seasonals  []float64
	observations []float64
	trained    bool
}

// NewHoltWintersModel creates a Holt-Winters model.
func NewHoltWintersModel(cfg HoltWintersConfig) *HoltWintersModel {
	if cfg.Alpha <= 0 || cfg.Alpha > 1 {
		cfg.Alpha = 0.3
	}
	if cfg.Beta <= 0 || cfg.Beta > 1 {
		cfg.Beta = 0.1
	}
	if cfg.Gamma <= 0 || cfg.Gamma > 1 {
		cfg.Gamma = 0.1
	}
	if cfg.Period < 2 {
		cfg.Period = 24
	}
	if cfg.SeedPeriods < 1 {
		cfg.SeedPeriods = 2
	}

	return &HoltWintersModel{
		cfg:        cfg,
		seasonals:  make([]float64, cfg.Period),
		observations: make([]float64, 0, cfg.Period*cfg.SeedPeriods),
	}
}

// Observe feeds a new observation and updates the model.
func (m *HoltWintersModel) Observe(value float64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.observations = append(m.observations, value)
	n := len(m.observations)

	if n == 1 {
		m.level = value
		m.trend = 0
		return
	}

	if !m.trained && n >= m.cfg.Period*m.cfg.SeedPeriods {
		m.initialize()
		m.trained = true
	}

	if m.trained {
		// Holt-Winters multiplicative update
		period := m.cfg.Period
		lastSeasonal := m.seasonals[(n-1)%period]

		var newLevel, newTrend float64
		if lastSeasonal != 0 {
			newLevel = m.cfg.Alpha*(value/lastSeasonal) + (1-m.cfg.Alpha)*(m.level+m.trend)
		} else {
			newLevel = m.cfg.Alpha*value + (1-m.cfg.Alpha)*(m.level+m.trend)
		}
		newTrend = m.cfg.Beta*(newLevel-m.level) + (1-m.cfg.Beta)*m.trend

		seasonalIdx := (n - 1) % period
		if m.level+m.trend != 0 {
			m.seasonals[seasonalIdx] = m.cfg.Gamma*(value/(m.level+m.trend)) + (1-m.cfg.Gamma)*m.seasonals[seasonalIdx]
		}

		m.level = newLevel
		m.trend = newTrend
	}
}

// Predict returns the predicted value `steps` time steps into the future.
func (m *HoltWintersModel) Predict(steps int) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.trained || len(m.observations) == 0 {
		if len(m.observations) == 0 {
			return 0
		}
		return m.observations[len(m.observations)-1]
	}

	prediction := (m.level + float64(steps)*m.trend)
	if m.cfg.Period > 0 {
		seasonalIdx := (len(m.observations) - 1 + steps) % m.cfg.Period
		prediction *= m.seasonals[seasonalIdx]
	}

	if prediction < 0 {
		prediction = 0
	}
	return prediction
}

// RMSE returns the root mean squared error on the training data.
func (m *HoltWintersModel) RMSE() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.trained || len(m.observations) < 2 {
		return 0
	}

	var sumSq float64
	count := 0
	for i := 1; i < len(m.observations); i++ {
		pred := m.level + float64(i)*m.trend
		if m.cfg.Period > 0 {
			seasonalIdx := i % m.cfg.Period
			pred *= m.seasonals[seasonalIdx]
		}
		err := m.observations[i] - pred
		sumSq += err * err
		count++
	}

	if count == 0 {
		return 0
	}
	return math.Sqrt(sumSq / float64(count))
}

// MAPE returns the Mean Absolute Percentage Error.
func (m *HoltWintersModel) MAPE() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.trained || len(m.observations) < 2 {
		return 0
	}

	var sumPct float64
	count := 0
	for i := 1; i < len(m.observations); i++ {
		pred := m.level + float64(i)*m.trend
		if m.cfg.Period > 0 {
			seasonalIdx := i % m.cfg.Period
			pred *= m.seasonals[seasonalIdx]
		}
		actual := m.observations[i]
		if actual != 0 {
			sumPct += math.Abs((actual - pred) / actual)
			count++
		}
	}

	if count == 0 {
		return 0
	}
	return (sumPct / float64(count)) * 100
}

// IsTrained returns true if the model has enough data for predictions.
func (m *HoltWintersModel) IsTrained() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.trained
}

func (m *HoltWintersModel) initialize() {
	// Initialize level as average of first period
	var sum float64
	for i := 0; i < m.cfg.Period; i++ {
		sum += m.observations[i]
	}
	m.level = sum / float64(m.cfg.Period)
	m.trend = 0

	// Initialize seasonal factors
	for i := 0; i < m.cfg.Period; i++ {
		if m.level != 0 {
			m.seasonals[i] = m.observations[i] / m.level
		} else {
			m.seasonals[i] = 1.0
		}
	}

	// Compute trend from average of second period minus first period
	if len(m.observations) >= m.cfg.Period*2 {
		var sum2 float64
		for i := m.cfg.Period; i < m.cfg.Period*2 && i < len(m.observations); i++ {
			sum2 += m.observations[i]
		}
		avg2 := sum2 / float64(min(m.cfg.Period, len(m.observations)-m.cfg.Period))
		m.trend = (avg2 - m.level) / float64(m.cfg.Period)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ── Adaptive Anomaly Detector ──────────────────────────────────────────────
//
// Uses moving Z-score to detect anomalies with adaptive thresholds.
// More sophisticated than fixed 3-sigma because it adapts to changing
// traffic patterns.

// AnomalyDetector flags data points that deviate significantly from the
// recent trailing window using modified Z-score.
type AnomalyDetector struct {
	mu     sync.Mutex
	window []float64
	limit  int
	threshold float64
}

// NewAnomalyDetector creates a detector with the given window size and
// Z-score threshold. threshold=3.0 means 3 standard deviations.
func NewAnomalyDetector(window int, threshold float64) *AnomalyDetector {
	if window <= 0 {
		window = 20
	}
	if threshold <= 0 {
		threshold = 3.0
	}
	return &AnomalyDetector{
		window:    make([]float64, 0, window),
		limit:     window,
		threshold: threshold,
	}
}

// Score returns the anomaly score for a new value. >1.0 = anomalous.
func (d *AnomalyDetector) Score(value float64) float64 {
	d.mu.Lock()
	defer d.mu.Unlock()

	if len(d.window) < 2 {
		d.window = append(d.window, value)
		return 0
	}

	// Compute median and MAD (Median Absolute Deviation)
	// More robust than mean/stddev for non-normal distributions
	median := percentile(d.window, 0.5)
	mads := make([]float64, len(d.window))
	for i, v := range d.window {
		mads[i] = math.Abs(v - median)
	}
	mad := percentile(mads, 0.5)
	if mad < 0.001 {
		mad = 0.001
	}

	// Modified Z-score: 0.6745 * (x - median) / MAD
	modifiedZ := 0.6745 * (value - median) / mad
	score := math.Abs(modifiedZ) / d.threshold

	// Add to window (FIFO)
	if len(d.window) >= d.limit {
		d.window = d.window[1:]
	}
	d.window = append(d.window, value)

	return score
}

// percentile computes the p-th percentile (0.0-1.0) of sorted data.
func percentile(data []float64, p float64) float64 {
	if len(data) == 0 {
		return 0
	}
	// Sort a copy
	sorted := make([]float64, len(data))
	copy(sorted, data)
	quickSort(sorted)

	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[len(sorted)-1]
	}

	idx := p * float64(len(sorted)-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	if lo == hi {
		return sorted[lo]
	}
	return sorted[lo] + (idx-float64(lo))*(sorted[hi]-sorted[lo])
}

func quickSort(a []float64) {
	if len(a) < 2 {
		return
	}
	pivot := a[len(a)/2]
	i, j := 0, len(a)-1
	for i <= j {
		for a[i] < pivot {
			i++
		}
		for a[j] > pivot {
			j--
		}
		if i <= j {
			a[i], a[j] = a[j], a[i]
			i++
			j--
		}
	}
	if i < len(a)-1 {
		quickSort(a[i:])
	}
	if j > 0 {
		quickSort(a[:j+1])
	}
}

// ── Ensemble Predictor ──────────────────────────────────────────────────────
//
// Combines Holt-Winters (statistical) with weight-based predictions for
// higher accuracy than any single model.

// EnsemblePredictor combines multiple forecast models.
type EnsemblePredictor struct {
	mu      sync.Mutex
	models  []*HoltWintersModel
	weights []float64
}

// NewEnsemblePredictor creates an ensemble with the given configurations.
func NewEnsemblePredictor(configs []HoltWintersConfig) *EnsemblePredictor {
	models := make([]*HoltWintersModel, len(configs))
	weights := make([]float64, len(configs))
	for i, cfg := range configs {
		models[i] = NewHoltWintersModel(cfg)
		weights[i] = 1.0 / float64(len(configs))
	}
	return &EnsemblePredictor{
		models:  models,
		weights: weights,
	}
}

// Observe feeds the same value to all models.
func (ep *EnsemblePredictor) Observe(value float64) {
	ep.mu.Lock()
	defer ep.mu.Unlock()
	for _, m := range ep.models {
		m.Observe(value)
	}
}

// Predict returns the weighted ensemble prediction.
func (ep *EnsemblePredictor) Predict(steps int) float64 {
	ep.mu.Lock()
	defer ep.mu.Unlock()

	var prediction float64
	var totalWeight float64
	for i, m := range ep.models {
		prediction += ep.weights[i] * m.Predict(steps)
		totalWeight += ep.weights[i]
	}
	if totalWeight > 0 {
		return prediction / totalWeight
	}
	return 0
}

// UpdateWeights dynamically adjusts model weights based on recent RMSE.
// Lower RMSE = higher weight (automatically learns which model performs best).
func (ep *EnsemblePredictor) UpdateWeights() {
	ep.mu.Lock()
	defer ep.mu.Unlock()

	var totalInverseRMSE float64
	rmses := make([]float64, len(ep.models))
	for i, m := range ep.models {
		r := m.RMSE()
		rmses[i] = r
		if r < 0.001 {
			r = 0.001
		}
		totalInverseRMSE += 1.0 / r
	}

	if totalInverseRMSE > 0 {
		for i := range ep.weights {
			ep.weights[i] = (1.0 / rmses[i]) / totalInverseRMSE
		}
	}
}
