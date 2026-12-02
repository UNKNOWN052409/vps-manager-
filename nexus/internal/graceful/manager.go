// Package graceful implements load shedding and graceful degradation for the
// Web Hosting Runtime. When resource pressure is detected, it proactively sheds
// non-critical traffic before the server crashes, maintaining availability for
// critical requests.
package graceful

import (
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/mlbridge"
)

// ── Level ───────────────────────────────────────────────────────────────────

// DegradationLevel represents how aggressive the load shedding is.
type DegradationLevel int

const (
	LevelNone    DegradationLevel = iota // normal operation
	LevelLight                           // cache aggressively, delay non-critical
	LevelModerate                        // shed non-critical requests, reduce keepalive
	LevelSevere                          // shed all non-essential, reduce workers
	LevelEmergency                       // minimal responsiveness, reject new connections
)

func (l DegradationLevel) String() string {
	switch l {
	case LevelNone:
		return "none"
	case LevelLight:
		return "light"
	case LevelModerate:
		return "moderate"
	case LevelSevere:
		return "severe"
	case LevelEmergency:
		return "emergency"
	default:
		return "unknown"
	}
}

// ── Config ──────────────────────────────────────────────────────────────────

// Config for the degradation manager.
type Config struct {
	// CPU thresholds for each degradation level
	CPULight      float64 // CPU% above this → light degradation
	CPUModerate   float64
	CPUSevere     float64
	CPUEmergency  float64

	// RAM thresholds
	RAMLight      float64
	RAMModerate   float64
	RAMSevere     float64
	RAMEmergency  float64

	// Connection thresholds
	ConnsLight    int // active connections above this → light
	ConnsModerate int
	ConnsSevere   int
	ConnsEmergency int

	// Cooldown prevents thrashing between levels
	Cooldown      time.Duration
}

// DefaultConfig returns sane defaults for a web server.
func DefaultConfig() *Config {
	return &Config{
		CPULight:      60.0,
		CPUModerate:   75.0,
		CPUSevere:     88.0,
		CPUEmergency:  95.0,
		RAMLight:      65.0,
		RAMModerate:   80.0,
		RAMSevere:     90.0,
		RAMEmergency:  97.0,
		ConnsLight:    100,
		ConnsModerate: 300,
		ConnsSevere:   500,
		ConnsEmergency: 800,
		Cooldown:      30 * time.Second,
	}
}

// ── Decision ────────────────────────────────────────────────────────────────

// Action describes what to do at the current degradation level.
type Action struct {
	Level           DegradationLevel `json:"level"`
	MaxConns        int              `json:"max_conns"`
	CacheTTLSeconds int              `json:"cache_ttl_seconds"`
	RejectNewConns  bool             `json:"reject_new_connections"`
	ReduceWorkers   bool             `json:"reduce_workers"`
	DisableFeatures []string         `json:"disable_features"`
	Reason          string           `json:"reason"`
}

// actionFor returns the degradation action for a given level.
func actionFor(level DegradationLevel, reason string) Action {
	a := Action{Level: level, Reason: reason}
	switch level {
	case LevelNone:
		a.MaxConns = 0 // unlimited
		a.CacheTTLSeconds = 30
	case LevelLight:
		a.MaxConns = 500
		a.CacheTTLSeconds = 120
		a.DisableFeatures = []string{"image_optimization"}
	case LevelModerate:
		a.MaxConns = 200
		a.CacheTTLSeconds = 300
		a.ReduceWorkers = true
		a.DisableFeatures = []string{"image_optimization", "log_streaming"}
	case LevelSevere:
		a.MaxConns = 50
		a.CacheTTLSeconds = 600
		a.ReduceWorkers = true
		a.DisableFeatures = []string{"image_optimization", "log_streaming", "analytics"}
	case LevelEmergency:
		a.MaxConns = 10
		a.CacheTTLSeconds = 3600
		a.RejectNewConns = true
		a.ReduceWorkers = true
		a.DisableFeatures = []string{"image_optimization", "log_streaming", "analytics",
			"file_upload", "admin_api", "metrics"}
	}
	return a
}

// ── Degradation Manager ─────────────────────────────────────────────────────

// Manager monitors resource usage and determines the appropriate degradation level.
// It implements N-level degradation: as pressure increases, more features are shed.
// The ML ceiling upgrade uses predictive degradation — it forecasts when pressure
// will reach the next level and pre-degrades before the threshold is hit.
type Manager struct {
	mu         sync.Mutex
	cfg        *Config
	current    DegradationLevel
	lastChange time.Time

	// ML predictor for proactive degradation
	predictor *Predictor

	// CatBoost client for resource prediction (ML ceiling upgrade)
	mlClient *mlbridge.Client

	// Callbacks
	onDegrade func(from, to DegradationLevel, action Action)
	onRecover func(from, to DegradationLevel, action Action)
}

// NewManager creates a graceful degradation manager.
func NewManager(cfg *Config) *Manager {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	return &Manager{
		cfg:        cfg,
		current:    LevelNone,
		lastChange: time.Now(),
		predictor:  NewPredictor(100),
	}
}

// Evaluate checks current resource usage and determines the appropriate
// degradation level. Returns the action to take.
func (m *Manager) Evaluate(cpu, ram float64, activeConns int) Action {
	m.mu.Lock()
	defer m.mu.Unlock()

	level := m.computeLevel(cpu, ram, activeConns)
	reason := m.buildReason(cpu, ram, activeConns, level)

	// Check cooldown: don't degrade/recover too fast
	if time.Since(m.lastChange) < m.cfg.Cooldown && level != LevelNone && m.current != LevelNone {
		level = m.current
		reason = "cooldown: " + m.current.String()
	}

	if level != m.current {
		old := m.current
		m.current = level
		m.lastChange = time.Now()

		action := actionFor(level, reason)
		if level > old && m.onDegrade != nil {
			m.onDegrade(old, level, action)
		} else if level < old && m.onRecover != nil {
			m.onRecover(old, level, action)
		}

		slog.Warn("Graceful degradation", "old", old, "level", level, "reason", reason)
		return action
	}

	return actionFor(level, reason)
}

// EvaluatePredictive uses the ML predictor to forecast future resource pressure
// and pre-degrades before the threshold is hit. This is the ceiling upgrade.
func (m *Manager) EvaluatePredictive(cpu, ram float64, activeConns int) Action {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Record current values for prediction
	m.predictor.Record(cpu, ram)

	// Predict resource usage in 30 seconds
	predCPU, predRAM := m.predictor.Predict(5) // 5 steps ahead

	// Use the higher of current vs predicted for decision
	evalCPU := math.Max(cpu, predCPU)
	evalRAM := math.Max(ram, predRAM)

	level := m.computeLevel(evalCPU, evalRAM, activeConns)
	reason := m.buildReason(evalCPU, evalRAM, activeConns, level)
	if predCPU > cpu || predRAM > ram {
		reason += " (predictive: CPU " + formatPct(predCPU) + ", RAM " + formatPct(predRAM) + ")"
	}

	if time.Since(m.lastChange) < m.cfg.Cooldown && level != LevelNone && m.current != LevelNone {
		level = m.current
	}

	if level != m.current {
		old := m.current
		m.current = level
		m.lastChange = time.Now()

		action := actionFor(level, reason)
		if level > old && m.onDegrade != nil {
			m.onDegrade(old, level, action)
		} else if level < old && m.onRecover != nil {
			m.onRecover(old, level, action)
		}

		slog.Warn("Predictive degradation", "old", old, "level", level, "reason", reason)
		return action
	}

	return actionFor(level, reason)
}

// Level returns the current degradation level.
func (m *Manager) Level() DegradationLevel {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current
}

// OnDegrade registers a callback for degradation events.
func (m *Manager) OnDegrade(fn func(from, to DegradationLevel, action Action)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onDegrade = fn
}

// OnRecover registers a callback for recovery events.
func (m *Manager) OnRecover(fn func(from, to DegradationLevel, action Action)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onRecover = fn
}

// SetMLClient attaches the CatBoost ML client for resource prediction.
func (m *Manager) SetMLClient(c *mlbridge.Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mlClient = c
}

// PredictResource uses CatBoost to forecast resource usage, falling back to
// linear prediction if the ML endpoint is unavailable.
func (m *Manager) PredictResource(cpu, ram float64, conns int) float64 {
	m.mu.Lock()
	mlClient := m.mlClient
	predictor := m.predictor
	m.mu.Unlock()

	if mlClient != nil {
		resp, err := mlClient.PredictResource(mlbridge.ResourceRequest{
			Features: []float64{cpu, ram, float64(conns), 0, 0, 0, 1.0},
		})
		if err == nil && resp != nil {
			avg := (resp.CPUPredicted + resp.RAMPredicted) / 2.0
			slog.Debug("[Graceful] CatBoost prediction", "cpu", resp.CPUPredicted, "ram", resp.RAMPredicted, "avg", avg)
			return avg
		}
		slog.Warn("[Graceful] CatBoost failed, falling back to linear", "err", err)
	}

	predCPU, predRAM := predictor.Predict(5)
	fallback := math.Max(predCPU, predRAM)
	slog.Debug("[Graceful] Linear fallback", "cpu", predCPU, "ram", predRAM, "fb", fallback)
	return fallback
}

func (m *Manager) computeLevel(cpu, ram float64, conns int) DegradationLevel {
	cfg := m.cfg
	score := 0.0

	if cpu >= cfg.CPUEmergency || ram >= cfg.RAMEmergency || conns >= cfg.ConnsEmergency {
		return LevelEmergency
	}
	if cpu >= cfg.CPUSevere || ram >= cfg.RAMSevere || conns >= cfg.ConnsSevere {
		return LevelSevere
	}
	if cpu >= cfg.CPUModerate || ram >= cfg.RAMModerate || conns >= cfg.ConnsModerate {
		return LevelModerate
	}
	if cpu >= cfg.CPULight || ram >= cfg.RAMLight || conns >= cfg.ConnsLight {
		return LevelLight
	}

	_ = score
	return LevelNone
}

func (m *Manager) buildReason(cpu, ram float64, conns int, level DegradationLevel) string {
	switch level {
	case LevelNone:
		return "normal operation"
	case LevelLight:
		return "CPU " + formatPct(cpu) + ", RAM " + formatPct(ram)
	case LevelModerate:
		return "CPU " + formatPct(cpu) + ", RAM " + formatPct(ram) + ", conns=" + itoa(conns)
	case LevelSevere:
		return "CPU " + formatPct(cpu) + ", RAM " + formatPct(ram) + ", conns=" + itoa(conns)
	case LevelEmergency:
		return "CRITICAL: CPU " + formatPct(cpu) + ", RAM " + formatPct(ram) + ", conns=" + itoa(conns)
	}
	return ""
}

func formatPct(v float64) string {
	if v >= 100 {
		return "100%"
	}
	return itoa(int(v)) + "%"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

// ── ML Predictor (Simple) ───────────────────────────────────────────────────
//
// Lightweight trend predictor for resource usage. Uses linear regression on
// the last N samples. Upgraded from no prediction to trend-aware for proactive
// degradation before thresholds are hit.

// Predictor forecasts future resource usage based on recent history.
type Predictor struct {
	mu        sync.Mutex
	samplesCPU []float64
	samplesRAM []float64
	max       int
}

// NewPredictor creates a resource predictor.
func NewPredictor(maxSamples int) *Predictor {
	return &Predictor{
		samplesCPU: make([]float64, 0, maxSamples),
		samplesRAM: make([]float64, 0, maxSamples),
		max:        maxSamples,
	}
}

// Record adds a measurement.
func (p *Predictor) Record(cpu, ram float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.samplesCPU = append(p.samplesCPU, cpu)
	p.samplesRAM = append(p.samplesRAM, ram)
	if len(p.samplesCPU) > p.max {
		p.samplesCPU = p.samplesCPU[1:]
		p.samplesRAM = p.samplesRAM[1:]
	}
}

// Predict forecasts resource usage `steps` time steps ahead.
func (p *Predictor) Predict(steps int) (cpu, ram float64) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.samplesCPU) < 2 {
		if len(p.samplesCPU) == 0 {
			return 0, 0
		}
		return p.samplesCPU[len(p.samplesCPU)-1], p.samplesRAM[len(p.samplesRAM)-1]
	}

	n := len(p.samplesCPU)
	slopeCPU := (p.samplesCPU[n-1] - p.samplesCPU[0]) / float64(n-1)
	slopeRAM := (p.samplesRAM[n-1] - p.samplesRAM[0]) / float64(n-1)

	predCPU := p.samplesCPU[n-1] + slopeCPU*float64(steps)
	predRAM := p.samplesRAM[n-1] + slopeRAM*float64(steps)

	if predCPU < 0 {
		predCPU = 0
	}
	if predRAM < 0 {
		predRAM = 0
	}

	return predCPU, predRAM
}
