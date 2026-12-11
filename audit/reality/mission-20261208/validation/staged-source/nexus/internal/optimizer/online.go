package optimizer

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// ── Online Optimizer ──

// MetricSnapshot is the live Fabric state used for objective evaluation.
type MetricSnapshot struct {
	AliveCells       int       `json:"alive_cells"`
	RecoveringCells  int       `json:"recovering_cells"`
	CrashedRecent    int       `json:"crashed_recent"`
	AvgCPUPercent    float64   `json:"avg_cpu_percent"`
	AvgRAMPercent    float64   `json:"avg_ram_percent"`
	AvgDiskPercent   float64   `json:"avg_disk_percent"`
	AvgLatencyMs     float64   `json:"avg_latency_ms"`
	ThroughputMBps   float64   `json:"throughput_mbps"`
	StaleConnections int       `json:"stale_connections"`
	Timestamp        time.Time `json:"timestamp"`
}

// EvaluationRecord stores one parameter evaluation.
type EvaluationRecord struct {
	Params    map[string]float64 `json:"params"`
	Fitness   float64            `json:"fitness"`
	Breakdown map[string]float64 `json:"breakdown"`
	Gen       int                `json:"generation"`
	Applied   bool               `json:"applied"`
	Timestamp time.Time          `json:"timestamp"`
}

// OnlineOptimizer is the ceiling-level passive optimization engine.
//
// It runs CMA-ES over Fabric's parameter domains, evaluates fitness from
// passively observed metrics, applies the best configurations, and persists
// its state across restarts.
//
// When CMA-ES converges, the optimizer automatically restarts with the
// converged parameters as the new starting point and bounds narrowed to
// the immediate neighborhood. This progressive narrowing drives the system
// to its true ceiling level across multiple restart cycles.
type OnlineOptimizer struct {
	mu            sync.RWMutex
	domains       []DomainParam
	params        map[string]float64
	cmaes         *CMAESState
	history       []EvaluationRecord
	snapshots     []MetricSnapshot
	bestParams    map[string]float64
	bestFitness   float64
	gen           int
	stateDir      string
	lastApplyTime time.Time
	applyCount    int

	// Current candidate being evaluated
	currentCandidate []float64
	candidateGen     int
	candidateSamples int
	candidateFitness float64
	candidateEvals   int // how many metric snapshots have been accumulated for this candidate

	// Convergence-driven restart
	RestartCount    int       // number of auto-restarts (narrowed refinements)
	convergedBest   []float64 // best params at convergence, used as next restart's mean
	restartCooldown time.Time // don't restart again until this time
}

// NewOnlineOptimizer creates the online optimizer with default parameters.
func NewOnlineOptimizer(stateDir string) *OnlineOptimizer {
	domains := FabricDomains()
	params := DefaultParams()
	n := len(domains)
	bounds := make([][2]float64, n)
	for i, d := range domains {
		bounds[i] = [2]float64{d.Min, d.Max}
	}

	cmaes := NewCMAES(n, bounds, nil)
	// Start from default params
	initial := make([]float64, n)
	for i, d := range domains {
		initial[i] = params[d.Name]
	}
	cmaes.InitFrom(initial)

	return &OnlineOptimizer{
		domains:    domains,
		params:     params,
		cmaes:      cmaes,
		history:    make([]EvaluationRecord, 0, 500),
		snapshots:  make([]MetricSnapshot, 0, 1000),
		bestParams: copyMap(params),
		stateDir:   stateDir,
	}
}

// Domains returns the optimizable parameter domains.
func (o *OnlineOptimizer) Domains() []DomainParam {
	return o.domains
}

// CurrentParams returns the currently active parameters.
func (o *OnlineOptimizer) CurrentParams() map[string]float64 {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return copyMap(o.params)
}

// BestParams returns the best parameters found so far.
func (o *OnlineOptimizer) BestParams() map[string]float64 {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return copyMap(o.bestParams)
}

// BestFitness returns the best fitness seen.
func (o *OnlineOptimizer) BestFitness() float64 {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.bestFitness
}

// Candidate returns the current candidate being evaluated.
func (o *OnlineOptimizer) Candidate() ([]float64, int, int) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.currentCandidate, o.candidateGen, o.candidateSamples
}

// AddSnapshot records a metric snapshot from the fleet.
func (o *OnlineOptimizer) AddSnapshot(s MetricSnapshot) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.snapshots = append(o.snapshots, s)
	if len(o.snapshots) > 1000 {
		o.snapshots = o.snapshots[len(o.snapshots)-1000:]
	}
}

// Evaluate computes the current objective from recent metric snapshots.
// Higher is better. Uses weighted combination of:
//   - Cell health: alive/(alive+recovering+crashed)
//   - Resource pressure: (100 - avgCPU) + (100 - avgRAM) + (100 - avgDisk)
//   - Latency quality: 1 - min(avgLatencyMs/500, 1)
//   - Throughput bonus: min(throughputMbps/100, 1)
func (o *OnlineOptimizer) Evaluate(snapshots []MetricSnapshot) (float64, map[string]float64) {
	if len(snapshots) == 0 {
		return 0, map[string]float64{}
	}
	// Use last N snapshots (up to 10)
	n := 10
	if len(snapshots) < n {
		n = len(snapshots)
	}
	recent := snapshots[len(snapshots)-n:]

	var avg MetricSnapshot
	for _, s := range recent {
		avg.AliveCells += s.AliveCells
		avg.RecoveringCells += s.RecoveringCells
		avg.CrashedRecent += s.CrashedRecent
		avg.AvgCPUPercent += s.AvgCPUPercent
		avg.AvgRAMPercent += s.AvgRAMPercent
		avg.AvgDiskPercent += s.AvgDiskPercent
		avg.AvgLatencyMs += s.AvgLatencyMs
		avg.ThroughputMBps += s.ThroughputMBps
	}
	nf := float64(n)
	avg.AliveCells = int(float64(avg.AliveCells)/nf + 0.5)
	avg.RecoveringCells = int(float64(avg.RecoveringCells)/nf + 0.5)
	avg.CrashedRecent = int(float64(avg.CrashedRecent)/nf + 0.5)
	avg.AvgCPUPercent /= nf
	avg.AvgRAMPercent /= nf
	avg.AvgDiskPercent /= nf
	avg.AvgLatencyMs /= nf
	avg.ThroughputMBps /= nf

	total := avg.AliveCells + avg.RecoveringCells + avg.CrashedRecent
	health := 0.0
	if total > 0 {
		health = float64(avg.AliveCells) / float64(total)
	}

	cpuScore := 1 - math.Min(avg.AvgCPUPercent/100, 1)
	ramScore := 1 - math.Min(avg.AvgRAMPercent/100, 1)
	diskScore := 1 - math.Min(avg.AvgDiskPercent/100, 1)
	resourceScore := 0.4*cpuScore + 0.35*ramScore + 0.25*diskScore

	latencyScore := 1 - math.Min(avg.AvgLatencyMs/500, 1)

	throughputScore := math.Min(avg.ThroughputMBps/200, 1)

	crashPenalty := 0.0
	if avg.CrashedRecent > 0 {
		crashPenalty = math.Min(float64(avg.CrashedRecent)*0.2, 0.8)
	}

	fitness := 0.35*health + 0.25*resourceScore + 0.15*latencyScore + 0.15*throughputScore - 0.10*crashPenalty
	fitness = math.Max(0, math.Min(1, fitness))

	breakdown := map[string]float64{
		"health":           health,
		"resource_score":   resourceScore,
		"latency_score":    latencyScore,
		"throughput_score": throughputScore,
		"crash_penalty":    crashPenalty,
		"alive_cells":      float64(avg.AliveCells),
		"avg_cpu":          avg.AvgCPUPercent,
		"avg_latency_ms":   avg.AvgLatencyMs,
		"avg_throughput":   avg.ThroughputMBps,
	}

	return fitness, breakdown
}

// Tick is called periodically (every ~60s) to advance the optimization.
func (o *OnlineOptimizer) Tick(ctx context.Context, currentMetrics MetricSnapshot) *EvaluationRecord {
	o.AddSnapshot(currentMetrics)

	o.mu.Lock()
	defer o.mu.Unlock()

	snapshots := make([]MetricSnapshot, len(o.snapshots))
	copy(snapshots, o.snapshots)

	// Evaluate current candidate or produce new one
	fitness, breakdown := o.Evaluate(snapshots)

	// Each candidate is evaluated over SAMPLES_PER_CANDIDATE metric snapshots
	// for a more reliable fitness signal before advancing CMA-ES.
	const samplesPerCandidate = 3

	if o.currentCandidate == nil || o.candidateSamples >= samplesPerCandidate {
		// Current candidate evaluated enough times. Record it.
		if o.currentCandidate != nil {
			params := make(map[string]float64)
			for i, d := range o.domains {
				params[d.Name] = o.currentCandidate[i]
			}
			rec := EvaluationRecord{
				Params:    params,
				Fitness:   o.candidateFitness,
				Breakdown: breakdown,
				Gen:       o.candidateGen,
				Timestamp: time.Now(),
			}
			o.history = append(o.history, rec)
			if len(o.history) > 500 {
				o.history = o.history[len(o.history)-500:]
			}

			// Track best
			if o.candidateFitness > o.bestFitness {
				o.bestFitness = o.candidateFitness
				for k, v := range params {
					o.bestParams[k] = v
				}
			}

			// Feed to CMA-ES
			popFvals := o.cmaes.PopFvals
			candidateIdx := findCandidateIndex(o.currentCandidate, o.cmaes.Pop)
			if candidateIdx >= 0 && candidateIdx < len(popFvals) {
				popFvals[candidateIdx] = o.candidateFitness
				// Check if all evaluated
				allDone := true
				for _, f := range popFvals {
					if f == 0 {
						allDone = false
						break
					}
				}
				if allDone {
					// Tell CMA-ES all results and update params
					o.cmaes.Tell(popFvals)
					// Apply new mean as current params
					best := o.cmaes.GetBest()
					mean := o.cmaes.Mean
					_ = best
					newParams := make([]float64, len(mean))
					copy(newParams, mean)
					// But apply best if it's better
					if o.cmaes.BestFval > o.candidateFitness || o.cmaes.Converged {
						copy(newParams, o.cmaes.BestParams)
					}
					o.applyParamsLocked(newParams)
					o.gen++
				}
			}
		}

		// Sample new population if needed
		if o.cmaes.Gen == 0 || o.generationComplete() {
			_ = o.cmaes.Sample()
		}

		// Pick next unevaluated candidate
		pop := o.cmaes.Pop
		fvals := o.cmaes.PopFvals
		foundNext := false
		for i, f := range fvals {
			if f == 0 && i < len(pop) {
				o.currentCandidate = make([]float64, len(pop[i]))
				copy(o.currentCandidate, pop[i])
				o.candidateGen = o.cmaes.Gen
				o.candidateSamples = 0
				o.candidateEvals = 0
				o.candidateFitness = 0
				foundNext = true
				break
			}
		}
		if !foundNext {
			// All evaluated already (should not happen), sample new pop
			pop = o.cmaes.Sample()
			if len(pop) > 0 {
				o.currentCandidate = make([]float64, len(pop[0]))
				copy(o.currentCandidate, pop[0])
				o.candidateGen = o.cmaes.Gen
				o.candidateSamples = 0
				o.candidateEvals = 0
				o.candidateFitness = 0
			}
		}

		// After sampling, check if CMA-ES converged. If so, auto-restart with
		// narrowed bounds around the best params for refinement-level optimization.
		if o.cmaes.Converged && time.Since(o.restartCooldown) > 5*time.Minute {
			o.autoRestartLocked()
		}
	} else {
		// Accumulate fitness for current candidate
		// Track both max and average for robustness
		o.candidateFitness = math.Max(o.candidateFitness, fitness)
		o.candidateEvals++
		// Weight by number of evals: more evals = more reliable, slight decay for outlier protection
		if o.candidateEvals > 1 {
			// Exponential moving average to smooth outliers
			o.candidateFitness = 0.7*o.candidateFitness + 0.3*fitness
		}
		o.candidateSamples++
	}

	// Persist state periodically
	if o.stateDir != "" && o.gen%5 == 0 {
		o.saveStateLocked()
	}

	return nil
}

func (o *OnlineOptimizer) generationComplete() bool {
	fvals := o.cmaes.PopFvals
	for _, f := range fvals {
		if f == 0 {
			return false
		}
	}
	return true
}

func findCandidateIndex(candidate []float64, pop [][]float64) int {
	for i, p := range pop {
		if len(p) != len(candidate) {
			continue
		}
		match := true
		for j := range p {
			if p[j] != candidate[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func (o *OnlineOptimizer) applyParamsLocked(params []float64) {
	for i, d := range o.domains {
		if i < len(params) {
			o.params[d.Name] = params[i]
		}
	}
	o.lastApplyTime = time.Now()
	o.applyCount++
}

// ApplyParams forcefully applies a custom parameter set.
func (o *OnlineOptimizer) ApplyParams(params map[string]float64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for k, v := range params {
		if _, ok := o.params[k]; ok {
			o.params[k] = v
		}
	}
	o.lastApplyTime = time.Now()
	o.applyCount++
}

// History returns the evaluation history.
func (o *OnlineOptimizer) History(limit int) []EvaluationRecord {
	o.mu.RLock()
	defer o.mu.RUnlock()
	n := len(o.history)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]EvaluationRecord, n)
	copy(out, o.history[len(o.history)-n:])
	// Reverse so newest first
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// Metrics returns recent metric snapshots.
func (o *OnlineOptimizer) Metrics(limit int) []MetricSnapshot {
	o.mu.RLock()
	defer o.mu.RUnlock()
	n := len(o.snapshots)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]MetricSnapshot, n)
	copy(out, o.snapshots[len(o.snapshots)-n:])
	return out
}

// CMAESState returns the current CMA-ES state.
func (o *OnlineOptimizer) CMAESState() SampleState {
	return o.cmaes.Snapshot()
}

// Status returns a full status snapshot.
func (o *OnlineOptimizer) Status() map[string]interface{} {
	o.mu.RLock()
	defer o.mu.RUnlock()

	params := make([]map[string]interface{}, 0, len(o.domains))
	for _, d := range o.domains {
		current := o.params[d.Name]
		params = append(params, map[string]interface{}{
			"name":        d.Name,
			"current":     current,
			"min":         d.Min,
			"max":         d.Max,
			"default":     d.Default,
			"unit":        d.Unit,
			"description": d.Description,
		})
	}

	cm := o.cmaes.Snapshot()

	return map[string]interface{}{
		"domain_count":      len(o.domains),
		"params":            params,
		"best_fitness":      o.bestFitness,
		"best_params":       copyMap(o.bestParams),
		"generation":        o.gen,
		"cmaes":             cm,
		"last_apply":        o.lastApplyTime.Format(time.RFC3339),
		"apply_count":       o.applyCount,
		"evaluation_count":  len(o.history),
		"snapshot_count":    len(o.snapshots),
		"state_persisted":   o.stateDir != "",
		"restart_count":     o.RestartCount,
		"candidate_evals":   o.candidateEvals,
		"samples_per_param": 3,
	}
}

// ── Persistence ──

// PersistDir returns the optimizer state directory.
func (o *OnlineOptimizer) PersistDir() string {
	return o.stateDir
}

// SaveState persists optimizer state to disk.
func (o *OnlineOptimizer) SaveState() error {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.saveStateLocked()
}

func (o *OnlineOptimizer) saveStateLocked() error {
	if o.stateDir == "" {
		return nil
	}
	if err := os.MkdirAll(o.stateDir, 0o700); err != nil {
		return err
	}
	state := struct {
		Params      map[string]float64 `json:"params"`
		BestParams  map[string]float64 `json:"best_params"`
		BestFitness float64            `json:"best_fitness"`
		Generation  int                `json:"generation"`
		ApplyCount  int                `json:"apply_count"`
		LastApply   time.Time          `json:"last_apply"`
		History     []EvaluationRecord `json:"history"`
		Snapshots   []MetricSnapshot   `json:"snapshots"`
		CMAESMean   []float64          `json:"cmaes_mean"`
		CMAESSigma  float64            `json:"cmaes_sigma"`
		CMAESBest   []float64          `json:"cmaes_best"`
		CMAESBestF  float64            `json:"cmaes_best_f"`
		CMAESGen    int                `json:"cmaes_gen"`
	}{
		Params:      o.params,
		BestParams:  o.bestParams,
		BestFitness: o.bestFitness,
		Generation:  o.gen,
		ApplyCount:  o.applyCount,
		LastApply:   o.lastApplyTime,
		History:     o.history,
		Snapshots:   o.snapshots,
		CMAESMean:   o.cmaes.Mean,
		CMAESSigma:  o.cmaes.Sigma,
		CMAESBest:   o.cmaes.BestParams,
		CMAESBestF:  o.cmaes.BestFval,
		CMAESGen:    o.cmaes.Gen,
	}

	b, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(o.stateDir, "optimizer-state.json.tmp")
	path := filepath.Join(o.stateDir, "optimizer-state.json")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadState restores optimizer state from disk.
func (o *OnlineOptimizer) LoadState() error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if o.stateDir == "" {
		return nil
	}
	path := filepath.Join(o.stateDir, "optimizer-state.json")
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var state struct {
		Params      map[string]float64 `json:"params"`
		BestParams  map[string]float64 `json:"best_params"`
		BestFitness float64            `json:"best_fitness"`
		Generation  int                `json:"generation"`
		ApplyCount  int                `json:"apply_count"`
		LastApply   time.Time          `json:"last_apply"`
		History     []EvaluationRecord `json:"history"`
		Snapshots   []MetricSnapshot   `json:"snapshots"`
		CMAESMean   []float64          `json:"cmaes_mean"`
		CMAESSigma  float64            `json:"cmaes_sigma"`
		CMAESBest   []float64          `json:"cmaes_best"`
		CMAESBestF  float64            `json:"cmaes_best_f"`
		CMAESGen    int                `json:"cmaes_gen"`
	}
	if err := json.Unmarshal(b, &state); err != nil {
		return err
	}
	if state.Params != nil {
		for k, v := range state.Params {
			o.params[k] = v
		}
	}
	if state.BestParams != nil {
		o.bestParams = state.BestParams
	}
	o.bestFitness = state.BestFitness
	o.gen = state.Generation
	o.applyCount = state.ApplyCount
	o.lastApplyTime = state.LastApply
	if state.History != nil {
		o.history = state.History
	}
	if state.Snapshots != nil {
		o.snapshots = state.Snapshots
	}
	if state.CMAESMean != nil {
		copy(o.cmaes.Mean, state.CMAESMean)
	}
	if state.CMAESSigma > 0 {
		o.cmaes.Sigma = state.CMAESSigma
	}
	if state.CMAESBest != nil {
		copy(o.cmaes.BestParams, state.CMAESBest)
	}
	if state.CMAESBestF != 0 {
		o.cmaes.BestFval = state.CMAESBestF
	}
	if state.CMAESGen > 0 {
		o.cmaes.Gen = state.CMAESGen
	}
	o.cmaes.Evals = len(o.history)
	// Reset convergence so we continue
	o.cmaes.Converged = false

	slog.Info("Optimizer state restored", "path", path, "params", len(o.params), "generations", o.gen, "fitness", o.bestFitness)
	return nil
}

func copyMap(m map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ── Status Text ──

// FormatStatus returns a human-readable status string.
func (o *OnlineOptimizer) FormatStatus() string {
	o.mu.RLock()
	defer o.mu.RUnlock()

	cm := o.cmaes.Snapshot()
	lines := fmt.Sprintf("Online Optimizer (CMA-ES) gen=%d eval=%d best=%.4f σ=%.3f converged=%v params=%d restarts=%d\n",
		cm.Gen, cm.Evals, cm.BestFval, cm.Sigma, cm.Converged, len(o.params), o.RestartCount)
	lines += fmt.Sprintf("Applied: %d times, last=%v | Candidate evals: %d\n", o.applyCount, o.lastApplyTime.Format("15:04:05"), o.candidateEvals)

	// Sort params by name
	names := make([]string, 0, len(o.params))
	for k := range o.params {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		val := o.params[name]
		// Find domain info
		for _, d := range o.domains {
			if d.Name == name {
				pct := (val - d.Min) / (d.Max - d.Min) * 100
				lines += fmt.Sprintf("  %s = %.1f %s [%.0f%%]\n", name, val, d.Unit, pct)
				break
			}
		}
	}

	if o.bestFitness > 0 {
		lines += fmt.Sprintf("Best fitness: %.4f\n", o.bestFitness)
	}
	if o.RestartCount > 0 {
		lines += fmt.Sprintf("Refinements: %d (progressively narrowing to ceiling)\n", o.RestartCount)
	}
	return lines
}

// Param returns the current value of a named parameter. Returns 0 if unknown.
func (o *OnlineOptimizer) Param(name string) float64 {
	o.mu.RLock()
	defer o.mu.RUnlock()
	v, ok := o.params[name]
	if !ok {
		return 0
	}
	return v
}

// InitGlobal sets the global Param function that subsystems use.
// Call once after creating the OnlineOptimizer.
func (o *OnlineOptimizer) InitGlobal() {
	Param.Store(func(name string) float64 {
		return o.Param(name)
	})
}

// autoRestartLocked restarts CMA-ES with narrowed bounds around the current
// best params. Called when CMA-ES converges (reached ceiling on current region).
// Must be called under o.mu.Lock().
func (o *OnlineOptimizer) autoRestartLocked() {
	bestCopy := make([]float64, o.cmaes.N)
	copy(bestCopy, o.cmaes.BestParams)
	o.convergedBest = bestCopy
	o.RestartCount++
	o.restartCooldown = time.Now()

	// Narrow bounds to ±15% of original range around the converged best params
	newBounds := make([][2]float64, len(o.domains))
	for i, d := range o.domains {
		range_ := d.Max - d.Min
		margin := range_ * 0.15
		lo := bestCopy[i] - margin
		hi := bestCopy[i] + margin
		if lo < d.Min {
			lo = d.Min
		}
		if hi > d.Max {
			hi = d.Max
		}
		// Ensure minimum range
		if hi-lo < range_*0.05 {
			mid := (lo + hi) / 2
			lo = mid - range_*0.025
			hi = mid + range_*0.025
		}
		newBounds[i] = [2]float64{lo, hi}
	}

	oldSigma := o.cmaes.Sigma
	n := o.cmaes.N
	o.cmaes = NewCMAES(n, newBounds, &CMAESConfig{
		PopSize:    o.cmaes.Config.PopSize,
		Mu:         o.cmaes.Config.Mu,
		SigmaInit:  0.1, // smaller sigma for refinement
		MaxGen:     o.cmaes.Config.MaxGen,
		TargetFval: o.cmaes.Config.TargetFval,
		Bounds:     newBounds,
	})
	o.cmaes.Sigma = oldSigma * 0.3 // narrower step size
	o.cmaes.InitFrom(bestCopy)

	// Apply the converged best params immediately
	o.applyParamsLocked(bestCopy)
	o.bestFitness = o.cmaes.BestFval

	slog.Info("Optimizer auto-restart", "restart", o.RestartCount, "sigma", o.cmaes.Sigma)
}

// Gen returns the current generation count.
func (o *OnlineOptimizer) Gen() int {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.gen
}
