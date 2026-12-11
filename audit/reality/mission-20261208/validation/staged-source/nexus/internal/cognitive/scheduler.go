// Package cognitive contains Fabric's passive plan scheduler.
//
// The package name is kept for compatibility, but the implementation is not
// ML-native. It answers questions like:
//
//	"If I delay 18 seconds, a GPU becomes free. Cost drops 40%.
//	 Data is already cached. Is that worth waiting for?"
//
// This is deterministic planning, not a learned scheduler.
//
// The passive scheduler:
//   - Scores timing, cost, cache locality, reliability, and constraints
//   - Simulates alternatives with deterministic formulas
//   - Plans execution sequences across time
//   - Records outcomes to adjust bounded local weights
//   - Produces explainable decisions for traces
package cognitive

import (
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/optimizer"
)

// ── Plan Candidate ──

// PlanCandidate represents one possible execution plan.
type PlanCandidate struct {
	ID               string        `json:"id"`
	CellID           string        `json:"cell_id"`
	Provider         string        `json:"provider"`
	Region           string        `json:"region"`
	WaitDuration     time.Duration `json:"wait_duration"` // how long to wait before executing
	ExecDuration     time.Duration `json:"exec_duration"` // estimated execution time
	TotalTime        time.Duration `json:"total_time"`    // wait + exec
	CostUSD          float64       `json:"cost_usd"`
	GPUCached        bool          `json:"gpu_cached"`   // model already on GPU
	DataCached       bool          `json:"data_cached"`  // data already local
	Confidence       float64       `json:"confidence"`   // 0.0-1.0
	Score            float64       `json:"score"`        // overall plan score
	Reasons          []string      `json:"reasons"`      // why this plan is good
	Risks            []string      `json:"risks"`        // what could go wrong
	Alternatives     []string      `json:"alternatives"` // other options considered
	PredictedOutcome string        `json:"predicted_outcome"`
}

// ── Getter methods for passive execution planner integration ──

// GetCellID returns the plan's target cell.
func (p PlanCandidate) GetCellID() string { return p.CellID }

// GetProvider returns the plan's provider.
func (p PlanCandidate) GetProvider() string { return p.Provider }

// GetCostUSD returns the plan's estimated cost.
func (p PlanCandidate) GetCostUSD() float64 { return p.CostUSD }

// GetTotalTime returns the plan's total estimated duration.
func (p PlanCandidate) GetTotalTime() time.Duration { return p.TotalTime }

// GetScore returns the plan's overall score.
func (p PlanCandidate) GetScore() float64 { return p.Score }

// GetReasons returns the plan's reasoning.
func (p PlanCandidate) GetReasons() []string { return p.Reasons }

// ── Constraints ──

// Constraints for execution planning.
type Constraints struct {
	MaxCostUSD      float64   `json:"max_cost_usd"`
	Deadline        time.Time `json:"deadline"`
	RequiresGPU     bool      `json:"requires_gpu"`
	MinVRAMGB       float64   `json:"min_vram_gb"`
	MaxLatencyMs    float64   `json:"max_latency_ms"`
	PreferredRegion string    `json:"preferred_region"`
	DataLocality    bool      `json:"data_locality"` // prefer where data is
	WorkloadType    string    `json:"workload_type"`
}

// ── Cell View ──

// CellView is what the scheduler knows about a Cell at planning time.
type CellView struct {
	ID             string    `json:"id"`
	Provider       string    `json:"provider"`
	Region         string    `json:"region"`
	CPUAvailable   float64   `json:"cpu_available"` // 0.0-1.0
	RAMAvailableGB float64   `json:"ram_available_gb"`
	GPUModel       string    `json:"gpu_model"`
	VRAMGB         float64   `json:"vram_gb"`
	GPUBusyUntil   time.Time `json:"gpu_busy_until"` // when GPU becomes free
	CostPerHour    float64   `json:"cost_per_hour"`
	CachedModels   []string  `json:"cached_models"` // models already on GPU
	CachedData     []string  `json:"cached_data"`   // data already local
	UptimePct      float64   `json:"uptime_pct"`
	WorkloadScore  float64   `json:"workload_score"` // 0.0-1.0 for this workload type
	MigrationCost  float64   `json:"migration_cost"` // cost to migrate here
	// Passive scores from the passive engine (bandwidth/latency EWMA)
	PassiveBandwidthScore float64 `json:"passive_bandwidth_score"` // higher is better
	PassiveLatencyScore   float64 `json:"passive_latency_score"`   // higher is better
}

// ── Passive Plan Scheduler ──

// Scheduler ranks execution sequences with deterministic scoring.
type Scheduler struct {
	mu                sync.RWMutex
	costWeight        float64 // weight for cost in scoring
	timeWeight        float64 // weight for time in scoring
	cacheWeight       float64 // weight for cache locality
	reliabilityWeight float64

	knowledge KnowledgeViewer // passive knowledge fabric data

	planHistory []PlanOutcome
	maxHistory  int

	// reservations tracks live Cell reservations keyed by cell ID.
	// Entries expire by TTL; ReserveCell purges stale ones lazily.
	reservations map[string]cellReservation
}

// PlanOutcome records what happened after a plan was chosen.
type PlanOutcome struct {
	PlanID         string        `json:"plan_id"`
	CellID         string        `json:"cell_id"`
	ActualCost     float64       `json:"actual_cost"`
	ActualDuration time.Duration `json:"actual_duration"`
	Successful     bool          `json:"successful"`
	ScoreDiff      float64       `json:"score_diff"` // predicted vs actual score
	Timestamp      time.Time     `json:"timestamp"`
}

// NewScheduler creates a passive plan scheduler.
func NewScheduler() *Scheduler {
	return &Scheduler{
		costWeight:        0.30,
		timeWeight:        0.25,
		cacheWeight:       0.20,
		reliabilityWeight: 0.25,
		planHistory:       make([]PlanOutcome, 0, 1000),
		maxHistory:        1000,
		reservations:      make(map[string]cellReservation),
	}
}

// Plan generates ranked execution plans for a workload across available Cells.
// This is the core planning function. It scores trade-offs with rules and weights.
func (s *Scheduler) Plan(workloadID string, constraints Constraints, cells []CellView) []PlanCandidate {
	var candidates []PlanCandidate

	for _, cell := range cells {
		// Quick filter: must satisfy hard constraints
		if constraints.RequiresGPU && cell.GPUModel == "" {
			continue
		}
		if constraints.MinVRAMGB > 0 && cell.VRAMGB < constraints.MinVRAMGB {
			continue
		}
		if constraints.MaxCostUSD > 0 && cell.CostPerHour > constraints.MaxCostUSD {
			continue
		}
		if constraints.PreferredRegion != "" && cell.Region != constraints.PreferredRegion {
			continue
		}

		// ── Reason about timing ──
		// If GPU is busy, consider waiting
		waitDuration := time.Duration(0)
		if cell.GPUBusyUntil.After(time.Now()) {
			waitDuration = time.Until(cell.GPUBusyUntil)
		}

		// ── Reason about cache ──
		modelCached := false
		dataCached := false
		for _, m := range cell.CachedModels {
			if m == workloadID {
				modelCached = true
				break
			}
		}
		if constraints.DataLocality && len(cell.CachedData) > 0 {
			dataCached = true
		}

		// ── Estimate execution duration ──
		// Base: compute time based on available resources
		execDuration := estimateDuration(constraints, cell)

		// If model cached, reduce execution time
		if modelCached {
			execDuration = time.Duration(float64(execDuration) * 0.7)
		}

		// ── Calculate cost ──
		totalHours := (waitDuration + execDuration).Hours()
		cost := cell.CostPerHour * totalHours
		if modelCached {
			cost *= 0.85 // cheaper because no model loading
		}

		// ── Build explanation ──
		reasons := buildReasons(constraints, cell, modelCached, dataCached, waitDuration, cost)
		risks := buildRisks(cell)

		// ── Compute plan score ──
		score := s.scorePlan(cell, constraints, waitDuration, execDuration, cost, modelCached, dataCached)

		// ── Estimated outcome ──
		outcome := fmt.Sprintf("Estimated: $%.4f, %v total (wait %v, exec %v)", cost, waitDuration+execDuration, waitDuration, execDuration)
		if modelCached {
			outcome += ". Model cached — 30%% faster, 15%% cheaper."
		}
		if waitDuration > 0 {
			outcome += fmt.Sprintf(". GPU frees in %v.", waitDuration)
		}

		candidate := PlanCandidate{
			ID:               fmt.Sprintf("plan-%s-%s-%x", workloadID[:min(8, len(workloadID))], cell.ID, time.Now().UnixNano()),
			CellID:           cell.ID,
			Provider:         cell.Provider,
			Region:           cell.Region,
			WaitDuration:     waitDuration,
			ExecDuration:     execDuration,
			TotalTime:        waitDuration + execDuration,
			CostUSD:          cost,
			GPUCached:        modelCached,
			DataCached:       dataCached,
			Confidence:       cell.WorkloadScore * (cell.UptimePct / 100.0),
			Score:            score,
			Reasons:          reasons,
			Risks:            risks,
			PredictedOutcome: outcome,
		}

		candidates = append(candidates, candidate)
	}

	// Sort by score descending
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Score > candidates[j].Score
	})

	// Add alternatives to each plan
	for i := range candidates {
		for j := range candidates {
			if i != j {
				candidates[i].Alternatives = append(candidates[i].Alternatives,
					fmt.Sprintf("%s on %s ($%.4f, %v)", candidates[j].CellID, candidates[j].Provider, candidates[j].CostUSD, candidates[j].TotalTime))
			}
		}
		if len(candidates[i].Alternatives) > 3 {
			candidates[i].Alternatives = candidates[i].Alternatives[:3]
		}
	}

	if len(candidates) == 0 {
		slog.Info("[Cognitive] Planned: 0 candidates", "workload", workloadID[:min(8, len(workloadID))])
		return candidates
	}
	slog.Info("[Cognitive] Planned", "workload", workloadID[:min(8, len(workloadID))], "candidates", len(candidates), "best_cell", candidates[0].CellID, "best_cost", candidates[0].CostUSD, "best_time", candidates[0].TotalTime)

	return candidates
}

// scorePlan computes a multi-factor score for a plan candidate.
func (s *Scheduler) scorePlan(cell CellView, constraints Constraints, wait, exec time.Duration, cost float64, modelCached, dataCached bool) float64 {
	score := 1.0

	// Cost score: cheaper is better
	if constraints.MaxCostUSD > 0 {
		costRatio := cost / constraints.MaxCostUSD
		if costRatio > 1 {
			return 0 // over budget
		}
		score -= costRatio * s.costWeight
	}

	// Time score: faster is better
	totalTime := wait + exec
	if !constraints.Deadline.IsZero() && totalTime > time.Until(constraints.Deadline) {
		score -= 0.5 * s.timeWeight // won't meet deadline
	} else {
		// Shorter is better
		timePenalty := math.Min(0.3, totalTime.Hours()/24.0*0.1)
		score -= timePenalty * s.timeWeight
	}

	// Cache score: cached = cheaper + faster
	if modelCached {
		score += 0.15 * s.cacheWeight
	}
	if dataCached {
		score += 0.10 * s.cacheWeight
	}

	// Reliability score
	score += (cell.UptimePct / 100.0) * s.reliabilityWeight

	// Workload compatibility
	score += cell.WorkloadScore * 0.10

	// Migration CPU threshold: when CPU availability drops below this
	// threshold (0.0-1.0), the plan score is penalized to trigger migration.
	// The optimizer tunes this value between 0.1 (tolerate very high CPU)
	// and 0.9 (migrate at slightest pressure). Default 0.30 = 30% free = migrate.
	cpuThreshold := optimizer.Get("scheduling_migration_cpu_threshold")
	if cpuThreshold < 0.05 {
		cpuThreshold = 0.30
	} else if cpuThreshold > 0.95 {
		cpuThreshold = 0.95
	}
	if cell.CPUAvailable < cpuThreshold {
		// CPU pressure penalizes the score; the closer CPU is to 0, the worse.
		cpuPenalty := (cpuThreshold - cell.CPUAvailable) * 0.3
		score -= cpuPenalty
	}

	// ── Passive bandwidth/latency boost ──
	// Cells with proven bandwidth and low latency get a small score boost.
	if cell.PassiveBandwidthScore > 0 {
		score += math.Min(0.10, cell.PassiveBandwidthScore*0.05)
	}
	if cell.PassiveLatencyScore > 0 {
		score += math.Min(0.10, cell.PassiveLatencyScore*0.05)
	}

	// ── Provider cost competitiveness boost ──
	// Cells with competitive pricing against known market rates get a boost.
	priceModel := optimizer.GetPriceModel()
	relScore := priceModel.RelativeCostScore(cell.Provider, cell.GPUModel)
	if relScore > 0.5 {
		score += math.Min(0.08, (relScore-0.5)*0.10)
	}

	// ── Knowledge fabric reliability/latency boost ──
	// Uses observed success rate and latency from the Knowledge Fabric.
	if s.knowledge != nil {
		if rate, ok := s.knowledge.SuccessRate(cell.ID, "success_rate"); ok {
			// Boost for high success rate, penalize for low
			score += (rate - 0.5) * 0.10
		}
		if lat, ok := s.knowledge.LatencyMs(cell.ID, "latency_ms"); ok && lat > 0 {
			// Lower latency = better; penalize if above 1000ms
			if lat > 1000 {
				score -= 0.05
			} else if lat < 100 {
				score += 0.05
			}
		}
	}

	return math.Max(0.01, score)
}

// estimateDuration estimates how long execution will take on a Cell.
func estimateDuration(constraints Constraints, cell CellView) time.Duration {
	// Base duration heuristic
	baseMinutes := 5.0

	// Scale by available resources
	if cell.CPUAvailable > 0 {
		baseMinutes /= cell.CPUAvailable
	}
	if cell.RAMAvailableGB > 8 {
		baseMinutes *= 0.8 // more RAM = faster
	}
	if constraints.RequiresGPU && cell.GPUModel != "" {
		baseMinutes *= 0.5 // GPU = much faster for GPU workloads
	}

	return time.Duration(baseMinutes * float64(time.Minute))
}

// buildReasons explains why this plan is good.
func buildReasons(constraints Constraints, cell CellView, modelCached, dataCached bool, wait time.Duration, cost float64) []string {
	var reasons []string

	if modelCached {
		reasons = append(reasons, fmt.Sprintf("Model already cached on %s — zero load time", cell.ID))
	}
	if dataCached {
		reasons = append(reasons, "Data already local — no transfer needed")
	}
	if wait == 0 {
		reasons = append(reasons, "Ready to execute immediately")
	} else if wait < time.Minute {
		reasons = append(reasons, fmt.Sprintf("GPU available in %.0fs — short wait", wait.Seconds()))
	} else {
		reasons = append(reasons, fmt.Sprintf("GPU frees in %v — consider trade-off", wait))
	}
	if cell.CostPerHour < 0.10 {
		reasons = append(reasons, fmt.Sprintf("Low cost: $%.4f/hr", cell.CostPerHour))
	}
	if cell.WorkloadScore > 0.8 {
		reasons = append(reasons, fmt.Sprintf("Proven compatibility: workload score %.0f%%", cell.WorkloadScore*100))
	}
	if cell.UptimePct > 99 {
		reasons = append(reasons, "Highly reliable: >99% uptime")
	}

	if len(reasons) == 0 {
		reasons = append(reasons, "Meets all constraints")
	}
	return reasons
}

// buildRisks identifies potential issues with this plan.
func buildRisks(cell CellView) []string {
	var risks []string
	if cell.UptimePct < 95 {
		risks = append(risks, fmt.Sprintf("Low reliability: %.0f%% uptime", cell.UptimePct))
	}
	if cell.WorkloadScore < 0.5 {
		risks = append(risks, "Limited workload compatibility data")
	}
	if cell.CostPerHour > 1.0 {
		risks = append(risks, fmt.Sprintf("High cost: $%.2f/hr", cell.CostPerHour))
	}
	return risks
}

// ── Reservation System ──
// Allows a plan to hold a slot on a Cell for a configurable TTL.
// Prevents double-booking of scarce resources (GPUs, high-memory nodes).

// Reservation represents a held slot on a Cell.
type Reservation struct {
	PlanID    string    `json:"plan_id"`
	CellID    string    `json:"cell_id"`
	ExpiresAt time.Time `json:"expires_at"`
	HeldBy    string    `json:"held_by"`
}

// cellReservation is one live reservation of a Cell by a plan.
type cellReservation struct {
	planID    string
	expiresAt time.Time
	holder    string
}

// ReserveCell creates a reservation for a plan on a Cell with given TTL.
// Returns false if the cell is already reserved by another plan (the
// existing reservation's expiry is returned so callers can back off).
// Expired reservations are purged lazily on access — no janitor goroutine.
func (s *Scheduler) ReserveCell(planID, cellID string, ttl time.Duration, holder string) (bool, time.Time) {
	if planID == "" || cellID == "" {
		return false, time.Time{}
	}
	if ttl <= 0 {
		ttl = time.Minute
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()

	// Lazy purge: drop expired entries so stale reservations can't block.
	for cid, res := range s.reservations {
		if now.After(res.expiresAt) {
			delete(s.reservations, cid)
		}
	}

	if existing, ok := s.reservations[cellID]; ok {
		if existing.planID != planID {
			return false, existing.expiresAt
		}
		// Same plan re-reserving: refresh the TTL.
	}

	expires := now.Add(ttl)
	s.reservations[cellID] = cellReservation{
		planID:    planID,
		expiresAt: expires,
		holder:    holder,
	}
	return true, expires
}

// ReleaseReservation explicitly releases the reservation held by a plan.
func (s *Scheduler) ReleaseReservation(planID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for cid, res := range s.reservations {
		if res.planID == planID {
			delete(s.reservations, cid)
			slog.Info("[Cognitive] Reservation released", "plan_id", planID[:min(12, len(planID))], "cell_id", cid)
			return
		}
	}
}

// IsReserved checks whether a Cell is currently reserved (expired
// reservations do not count).
func (s *Scheduler) IsReserved(cellID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	res, ok := s.reservations[cellID]
	if !ok {
		return false
	}
	return time.Now().Before(res.expiresAt)
}

// ── Weight Adaptation ──
// Automatically adjusts scoring weights based on plan outcome history.
// Uses a simple EWMA: newWeight = oldWeight * (1 - rate) + adjustment * rate

const weightAdaptationRate = 0.10 // how fast weights adapt (0.0-1.0)

// adaptWeights inspects the last N outcomes and adjusts weights to
// put more emphasis on what matters for success.
func (s *Scheduler) adaptWeights() {
	if len(s.planHistory) < 5 {
		return // need minimum samples
	}

	// Take last 10 outcomes for adaptation window
	window := s.planHistory
	if len(window) > 10 {
		window = window[len(window)-10:]
	}

	// Calculate success rate per dimension by comparing successful vs failed plans
	successCount := 0
	totalCost := 0.0
	totalDuration := time.Duration(0)
	failedCost := 0.0
	failedDuration := time.Duration(0)

	for _, o := range window {
		if o.Successful {
			successCount++
			totalCost += o.ActualCost
			totalDuration += o.ActualDuration
		} else {
			failedCost += o.ActualCost
			failedDuration += o.ActualDuration
		}
	}

	if successCount == 0 || successCount == len(window) {
		return // no diversity to adapt from
	}

	successRate := float64(successCount) / float64(len(window))

	// If success rate is low, cost might be too aggressive — shift weight
	switch {
	case successRate < 0.5:
		// Poor success: de-emphasize cost (cheap plans failing), boost reliability
		s.costWeight = math.Max(0.10, s.costWeight*(1-weightAdaptationRate))
		s.reliabilityWeight = math.Min(0.50, s.reliabilityWeight*(1+weightAdaptationRate))
		s.timeWeight = math.Max(0.10, s.timeWeight*(1-weightAdaptationRate*0.5))

	case successRate > 0.9:
		// Excellent success: may be too conservative, boost cost+time
		s.costWeight = math.Min(0.50, s.costWeight*(1+weightAdaptationRate*0.5))
		s.reliabilityWeight = math.Max(0.10, s.reliabilityWeight*(1-weightAdaptationRate*0.5))

	default:
		// Moderate success: fine-tune
		avgCost := totalCost / float64(successCount)
		avgFailCost := 0.0
		if len(window)-successCount > 0 {
			avgFailCost = failedCost / float64(len(window)-successCount)
		}
		if avgFailCost > avgCost*1.5 {
			// Failures are more expensive — emphasize cost
			s.costWeight = math.Min(0.50, s.costWeight*(1+weightAdaptationRate*0.3))
		}
	}

	slog.Info("[Cognitive] Weights adapted",
		"cost", s.costWeight, "time", s.timeWeight, "cache", s.cacheWeight, "reliability", s.reliabilityWeight,
		"success", successCount, "total", len(window), "rate", successRate*100)
}

// ── Plan Execution & Passive Updates ──

// RecordOutcome records what actually happened after executing a plan.
// This feeds bounded local statistics so future plans can be scored better.
func (s *Scheduler) RecordOutcome(planID, cellID string, actualCost float64, actualDuration time.Duration, successful bool) {
	s.mu.Lock()

	// Find the predicted values for this plan
	outcome := PlanOutcome{
		PlanID:         planID,
		CellID:         cellID,
		ActualCost:     actualCost,
		ActualDuration: actualDuration,
		Successful:     successful,
		ScoreDiff:      0, // would need predicted cost
		Timestamp:      time.Now(),
	}

	s.planHistory = append(s.planHistory, outcome)
	if len(s.planHistory) > s.maxHistory {
		s.planHistory = s.planHistory[1:]
	}

	// Auto-adapt weights based on outcome
	s.adaptWeights()

	s.mu.Unlock()

	slog.Info("[Cognitive] Plan outcome", "plan_id", planID[:min(12, len(planID))], "cell", cellID, "cost", actualCost, "duration", actualDuration, "success", successful)
}

// Stats returns scheduler statistics.
func (s *Scheduler) Stats() map[string]interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()

	successCount := 0
	for _, o := range s.planHistory {
		if o.Successful {
			successCount++
		}
	}
	successRate := 0.0
	if len(s.planHistory) > 0 {
		successRate = float64(successCount) / float64(len(s.planHistory))
	}

	return map[string]interface{}{
		"total_plans":        len(s.planHistory),
		"success_rate":       math.Round(successRate*1000) / 10,
		"cost_weight":        s.costWeight,
		"time_weight":        s.timeWeight,
		"cache_weight":       s.cacheWeight,
		"reliability_weight": s.reliabilityWeight,
	}
}

// ReliabilityWeight returns the current reliability weight value.
func (s *Scheduler) ReliabilityWeight() float64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.reliabilityWeight
}

// SetReliabilityWeight sets the reliability weight.
func (s *Scheduler) SetReliabilityWeight(w float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reliabilityWeight = w
}

// SnapshotWeights returns a map of all weight values.
func (s *Scheduler) SnapshotWeights() map[string]float64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return map[string]float64{
		"cost_weight":        s.costWeight,
		"time_weight":        s.timeWeight,
		"cache_weight":       s.cacheWeight,
		"reliability_weight": s.reliabilityWeight,
	}
}

// KnowledgeViewer is implemented by the Knowledge Fabric to provide reliability/latency data.
type KnowledgeViewer interface {
	SuccessRate(target, key string) (float64, bool)
	LatencyMs(target, key string) (float64, bool)
}

// SetKnowledge attaches a Knowledge Fabric viewer for passive observation data.
func (s *Scheduler) SetKnowledge(k KnowledgeViewer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.knowledge = k
}
