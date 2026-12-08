package planner

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/intent"
)

// ── Interfaces ──

// CellProvider abstracts the fleet manager for querying available Cells.
type CellProvider interface {
	ListAlive() []CellInfo
	GetCell(id string) (CellInfo, bool)
	GetReservoir() ReservoirSummary
}

// CellInfo is the minimal Cell data the planner needs for scoring.
// The planner does not depend on the full fleet.Node type.
type CellInfo struct {
	ID            string
	Provider      string // e.g. "digitalocean", "aws", "home-pc"
	Region        string
	Status        string
	CPUUsage      float64 // 0.0–1.0
	RAMUsage      float64 // 0.0–1.0
	RAMTotalGB    float64
	CPUCores      int
	GPUCount      int
	GPUModel      string
	VRAMGB        float64
	DiskGB        uint64
	DiskFreeGB    uint64
	BandwidthGbps float64
	CostPerHour   float64
	IsGPU         bool
}

// ReservoirSummary aggregates resource totals across all Cells.
type ReservoirSummary struct {
	TotalCPUCores float64
	TotalRAMGB    float64
	TotalGPUs     int
	AliveCount    int
}

// ReliabilitySource provides historical reliability data per provider or Cell.
type ReliabilitySource interface {
	ProviderReliability(provider string) float64 // 0.0–1.0, -1 = unknown
}

// TraceRecorder records a completed plan as a trace for the Trace UI.
type TraceRecorder interface {
	RecordTrace(intentID string, plan *ExecutionPlan, candidates []CandidateEvaluation)
}

// DataLocalityQuerier abstracts data locality scoring.
type DataLocalityQuerier interface {
	ScoreLocality(datasetID, cellID string) float64
}

// CapabilityScorer scores how well a Cell's capabilities match intent requirements.
// When set, the planner delegates capability fit scoring to this interface instead
// of using the built-in RAM/GPU heuristic.
type CapabilityScorer interface {
	// ScoreCapabilityFit returns a 0.0–1.0 score for how well cellID matches
	// the given intent's requirements. Higher is better.
	ScoreCapabilityFit(cellID string, goal string, budgetMaxRAMGB float64, budgetMaxGPUs int) float64
}

// ── Score Weights ──

// DefaultScoreWeights are the default weights for scoring dimensions.
// These sum to 1.0 and can be overridden via planner config.
var DefaultScoreWeights = ScoreWeights{
	CapabilityFit:  0.40,
	CostEfficiency: 0.25,
	Reliability:    0.15,
	DataLocality:   0.10,
	Affinity:       0.10,
}

// ScoreWeights controls how each dimension contributes to the final Cell score.
type ScoreWeights struct {
	CapabilityFit  float64 `json:"capability_fit"`
	CostEfficiency float64 `json:"cost_efficiency"`
	Reliability    float64 `json:"reliability"`
	DataLocality   float64 `json:"data_locality"`
	Affinity       float64 `json:"affinity"`
}

// Validate ensures weights sum to approximately 1.0.
func (w ScoreWeights) Validate() error {
	for _, value := range []float64{w.CapabilityFit, w.CostEfficiency, w.Reliability, w.DataLocality, w.Affinity} {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return fmt.Errorf("score weights must be finite and nonnegative")
		}
	}
	total := w.CapabilityFit + w.CostEfficiency + w.Reliability + w.DataLocality + w.Affinity
	if total < 0.99 || total > 1.01 {
		return fmt.Errorf("score weights sum to %.2f, expected ~1.0", total)
	}
	return nil
}

// ── Planner ──

// Planner converts intents into optimal execution plans.
// It is stateless between Plan() calls (all state is in the injected sources).
type Planner struct {
	mu       sync.RWMutex
	config   Config
	rel      ReliabilitySource
	dlq      DataLocalityQuerier
	traceRec TraceRecorder
	capScr   CapabilityScorer

	// Statistics
	totalPlans       int
	totalRejected    int
	avgCellsScored   float64
	totalCellsScored int
}

// scoredCell is an internal type pairing a CellInfo with its evaluation.
type scoredCell struct {
	info       CellInfo
	evaluation CandidateEvaluation
}

// Config controls planner behavior.
type Config struct {
	ScoreWeights           ScoreWeights
	MaxCandidates          int     // max Cells to return in final plan (0 = unlimited)
	MinReliabilityScore    float64 // Cells below this are excluded (0.0–1.0, 0 = no filter)
	DefaultCostPerHour     float64 // used when Cell doesn't report cost
	BudgetOvershootRatio   float64 // how much over budget is tolerated (1.0 = none, 1.1 = 10%)
	AllowFallbackToAnyCell bool    // soft preference fallback only; never overrides hard eligibility
}

// DefaultConfig returns a sensible default configuration.
func DefaultConfig() Config {
	return Config{
		ScoreWeights:           DefaultScoreWeights,
		MaxCandidates:          10,
		MinReliabilityScore:    0.0,  // no filter by default
		DefaultCostPerHour:     0.25, // $0.25/hr default
		BudgetOvershootRatio:   1.0,  // no budget overshoot allowed
		AllowFallbackToAnyCell: true,
	}
}

// ── Construction ──

// New creates a new Planner with the given dependencies.
func New(rel ReliabilitySource, dlq DataLocalityQuerier) *Planner {
	return &Planner{
		config: DefaultConfig(),
		rel:    rel,
		dlq:    dlq,
	}
}

// NewWithConfig creates a Planner with a custom configuration.
func NewWithConfig(cfg Config, rel ReliabilitySource, dlq DataLocalityQuerier) (*Planner, error) {
	if err := cfg.ScoreWeights.Validate(); err != nil {
		return nil, err
	}
	return &Planner{
		config: cfg,
		rel:    rel,
		dlq:    dlq,
	}, nil
}

// SetTraceRecorder attaches a trace recorder for post-plan audit trails.
func (p *Planner) SetTraceRecorder(rec TraceRecorder) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.traceRec = rec
}

// SetCapabilityScorer attaches a CapabilityScorer for semantic capability matching.
// When set, the planner delegates capability fit scoring to this interface instead
// of using the built-in RAM/GPU heuristic.
func (p *Planner) SetCapabilityScorer(scorer CapabilityScorer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.capScr = scorer
}

// SetConfig replaces the planner config at runtime.
func (p *Planner) SetConfig(cfg Config) error {
	if err := cfg.ScoreWeights.Validate(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.config = cfg
	return nil
}

// ── Public Types ──

// PlanResult is the output of a planning operation.
type PlanResult struct {
	IntentID               string                `json:"intent_id"`
	Label                  string                `json:"label"`
	Goal                   string                `json:"goal"`
	Status                 string                `json:"status"` // "solved", "rejected", "partial"
	ExecutionPlan          *ExecutionPlan        `json:"execution_plan,omitempty"`
	Candidates             []CandidateEvaluation `json:"candidates"`
	EligibleCellIDs        []string              `json:"eligible_cell_ids"` // complete pool, independent of MaxCandidates
	HardEligibilityFailure bool                  `json:"hard_eligibility_failure,omitempty"`
	TotalCostUSD           float64               `json:"total_cost_usd"`
	TotalTimeEst           time.Duration         `json:"total_time_est"`
	RejectionCause         string                `json:"rejection_cause,omitempty"`
	CreatedAt              time.Time             `json:"created_at"`
}

// ExecutionPlan is the final plan with Cell assignments for each intent step.
type ExecutionPlan struct {
	Steps       []AssignedStep `json:"steps"`
	TotalCost   float64        `json:"total_cost"`
	TotalTime   time.Duration  `json:"total_time"`
	Checkpoints int            `json:"checkpoints"`
}

// AssignedStep pairs a step from the intent's execution plan with an assigned Cell.
type AssignedStep struct {
	StepID        string        `json:"step_id"`
	Action        string        `json:"action"`
	Label         string        `json:"label"`
	CellID        string        `json:"cell_id"`
	EstimatedCost float64       `json:"estimated_cost"`
	EstimatedTime time.Duration `json:"estimated_time"`
}

// CandidateEvaluation is the full scoring breakdown for a single Cell.
type CandidateEvaluation struct {
	CellID     string  `json:"cell_id"`
	Provider   string  `json:"provider"`
	Region     string  `json:"region"`
	FinalScore float64 `json:"final_score"` // weighted composite 0.0–1.0

	// Per-dimension scores (raw, before weighting)
	CapabilityFitScore  float64 `json:"capability_fit_score"`
	CostEfficiencyScore float64 `json:"cost_efficiency_score"`
	ReliabilityScore    float64 `json:"reliability_score"`
	DataLocalityScore   float64 `json:"data_locality_score"`
	AffinityScore       float64 `json:"affinity_score"`

	// Cost information
	EstimatedCostPerHour float64 `json:"estimated_cost_per_hour"`
	EstimatedTotalCost   float64 `json:"estimated_total_cost"`

	// Human-readable reasons
	Eligible     bool     `json:"eligible"` // hard minima checked before preference ranking
	Accepted     bool     `json:"accepted"`
	RejectReason string   `json:"reject_reason,omitempty"`
	Strengths    []string `json:"strengths,omitempty"`
	Weaknesses   []string `json:"weaknesses,omitempty"`
}

// ── Core Planning Logic ──

// Plan produces an optimal execution plan for the given intent.
// It evaluates all available Cells, scores them, and assigns the best ones
// to each step in the intent's execution graph.
//
// The planner is deterministic: same intent + same Cell state = same plan.
func (p *Planner) Plan(ctx context.Context, cells []CellInfo, it *intent.Intent, requiredDataIDs []string) (*PlanResult, error) {
	p.mu.Lock()
	p.totalPlans++
	p.mu.Unlock()

	start := time.Now()

	if it == nil {
		return nil, fmt.Errorf("intent is nil")
	}

	// Validate that we have Cells to work with.
	if len(cells) == 0 {
		p.mu.Lock()
		p.totalRejected++
		p.mu.Unlock()
		return &PlanResult{
			IntentID:       it.ID,
			Label:          it.Label,
			Goal:           it.Goal,
			Status:         "rejected",
			RejectionCause: "no Cells available",
			CreatedAt:      time.Now(),
		}, nil
	}

	// Phase 1: Evaluate and score every Cell.
	// First, check for pinned cells — if the intent is pinned to a specific Cell,
	// filter out all others. This is a hard constraint executed before scoring.
	filteredCells := cells
	if it.Tags != nil {
		if pinnedCell, ok := it.Tags["pinned_cell"]; ok && pinnedCell != "" {
			var matched []CellInfo
			for _, cell := range cells {
				if cell.ID == pinnedCell {
					matched = append(matched, cell)
					break
				}
			}
			if len(matched) == 0 {
				p.mu.Lock()
				p.totalRejected++
				p.mu.Unlock()
				return &PlanResult{
					IntentID:       it.ID,
					Label:          it.Label,
					Goal:           it.Goal,
					Status:         "rejected",
					RejectionCause: "pinned cell " + pinnedCell + " not found in available Cells",
					CreatedAt:      time.Now(),
				}, nil
			}
			filteredCells = matched
		}
	}

	p.mu.Lock()
	p.totalCellsScored += len(filteredCells)
	avgBefore := p.avgCellsScored
	if p.totalPlans > 1 {
		p.avgCellsScored = avgBefore + (float64(len(filteredCells))-avgBefore)/float64(p.totalPlans)
	} else {
		p.avgCellsScored = float64(len(filteredCells))
	}
	p.mu.Unlock()

	var scoredList []scoredCell
	var ineligible []CandidateEvaluation
	var eligibleIDs []string
	for _, cell := range filteredCells {
		eval := p.evaluateCell(cell, it, requiredDataIDs)
		if !eval.Eligible {
			ineligible = append(ineligible, eval)
			continue
		}
		eligibleIDs = append(eligibleIDs, cell.ID)
		scoredList = append(scoredList, scoredCell{info: cell, evaluation: eval})
	}
	if len(scoredList) == 0 {
		p.mu.Lock()
		p.totalRejected++
		p.mu.Unlock()
		return &PlanResult{
			IntentID: it.ID, Label: it.Label, Goal: it.Goal, Status: "rejected",
			Candidates: ineligible, HardEligibilityFailure: true,
			RejectionCause: "no hard-eligible Cells; fallback must not relax resource requirements",
			CreatedAt:      time.Now(),
		}, nil
	}

	// Phase 2: Sort by final score descending.
	sort.Slice(scoredList, func(i, j int) bool {
		return scoredList[i].evaluation.FinalScore > scoredList[j].evaluation.FinalScore
	})

	// Phase 3: Constraint check — budget and deadline.
	if err := p.checkConstraints(it, scoredList); err != nil {
		p.mu.Lock()
		p.totalRejected++
		p.mu.Unlock()
		evals := make([]CandidateEvaluation, 0, len(scoredList))
		for _, s := range scoredList {
			evals = append(evals, s.evaluation)
		}
		return &PlanResult{
			IntentID:       it.ID,
			Label:          it.Label,
			Goal:           it.Goal,
			Status:         "rejected",
			Candidates:     evals,
			RejectionCause: err.Error(),
			CreatedAt:      time.Now(),
		}, nil
	}

	// Phase 4: Build the final plan — assign best Cells to steps.
	plan := p.buildPlan(it, scoredList)

	// Phase 5: Collect all candidate evaluations.
	evals := make([]CandidateEvaluation, 0, len(scoredList))
	topCount := p.config.MaxCandidates
	if topCount <= 0 || topCount > len(scoredList) {
		topCount = len(scoredList)
	}
	for i := 0; i < topCount; i++ {
		s := scoredList[i]
		rejected := false
		reason := ""
		if i >= len(plan.Steps) {
			rejected = true
			reason = "lower score than selected candidates"
		}
		e := s.evaluation
		e.Accepted = !rejected
		e.RejectReason = reason
		evals = append(evals, e)
	}

	result := &PlanResult{
		IntentID:        it.ID,
		Label:           it.Label,
		Goal:            it.Goal,
		Status:          "solved",
		ExecutionPlan:   plan,
		Candidates:      evals,
		EligibleCellIDs: eligibleIDs,
		TotalCostUSD:    plan.TotalCost,
		TotalTimeEst:    plan.TotalTime,
		CreatedAt:       time.Now(),
	}

	// Phase 6: Record trace if recorder is attached.
	p.mu.RLock()
	if p.traceRec != nil {
		p.traceRec.RecordTrace(it.ID, plan, evals)
	}
	p.mu.RUnlock()

	logPlanned(it.ID, len(cells), len(plan.Steps), plan.TotalCost, time.Since(start))
	return result, nil
}

// ── Cell Evaluation ──

// evaluateCell computes the full scoring breakdown for a single Cell against the intent.
func (p *Planner) evaluateCell(cell CellInfo, it *intent.Intent, dataIDs []string) CandidateEvaluation {
	w := p.config.ScoreWeights

	eval := CandidateEvaluation{
		CellID:               cell.ID,
		Provider:             cell.Provider,
		Region:               cell.Region,
		EstimatedCostPerHour: cell.CostPerHour,
	}

	// 1. Capability fit
	capScore := p.scoreCapabilityFit(cell, it)
	if math.IsNaN(capScore) || math.IsInf(capScore, 0) || capScore <= 0 || capScore > 1 {
		eval.RejectReason = "capability eligibility absent, zero, or invalid"
		return eval
	}
	eval.Eligible = true
	eval.CapabilityFitScore = capScore

	// 2. Cost efficiency
	costScore := p.scoreCostEfficiency(cell, it)
	eval.CostEfficiencyScore = costScore

	// 3. Reliability
	relScore := p.scoreReliability(cell)
	eval.ReliabilityScore = relScore

	// 4. Data locality
	locScore := p.scoreDataLocality(cell, dataIDs)
	eval.DataLocalityScore = locScore

	// 5. Affinity
	affScore := p.scoreAffinity(cell, it)
	eval.AffinityScore = affScore

	// Composite score
	eval.FinalScore = clamp(
		capScore*w.CapabilityFit+
			costScore*w.CostEfficiency+
			relScore*w.Reliability+
			locScore*w.DataLocality+
			affScore*w.Affinity,
		0, 1,
	)

	if math.IsNaN(eval.FinalScore) || math.IsInf(eval.FinalScore, 0) {
		eval.Eligible = false
		eval.FinalScore = 0
		eval.RejectReason = "invalid ranking evidence"
		return eval
	}

	// Build strengths and weaknesses
	eval.Strengths = buildStrengths(capScore, costScore, relScore, locScore, affScore)
	eval.Weaknesses = buildWeaknesses(capScore, costScore, relScore, locScore, affScore)

	return eval
}

// scoreCapabilityFit scores how well this Cell's resources match the intent's requirements.
// If a CapabilityScorer is set, delegates to it. Otherwise uses the built-in heuristic.
func (p *Planner) scoreCapabilityFit(cell CellInfo, it *intent.Intent) float64 {
	p.mu.RLock()
	scorer := p.capScr
	p.mu.RUnlock()

	if scorer != nil {
		maxRAM := 0.0
		maxGPUs := 0
		if it != nil && it.Budget != nil {
			maxRAM = it.Budget.MaxRAMGB
			maxGPUs = it.Budget.MaxGPUs
		}
		return scorer.ScoreCapabilityFit(cell.ID, it.Goal, maxRAM, maxGPUs)
	}

	if it == nil || it.Budget == nil {
		// No constraints: any Cell is fine, but prefer healthier ones
		return 1.0 - math.Max(cell.CPUUsage, cell.RAMUsage)*0.3
	}

	b := it.Budget
	score := 1.0
	reasons := 0

	// RAM check
	if b.MaxRAMGB > 0 {
		if cell.RAMTotalGB >= b.MaxRAMGB {
			score *= 1.0
		} else if cell.RAMTotalGB > 0 {
			score *= cell.RAMTotalGB / b.MaxRAMGB
		}
		reasons++
	}

	// GPU check
	if b.MaxGPUs > 0 {
		if cell.GPUCount >= b.MaxGPUs {
			score *= 1.0
		} else if cell.GPUCount > 0 {
			score *= float64(cell.GPUCount) / float64(b.MaxGPUs)
		} else {
			score *= 0.3
		}
		reasons++
	}

	// Resource pressure penalty
	if cell.CPUUsage > 0.85 {
		score *= 0.85
	} else if cell.CPUUsage > 0.70 {
		score *= 0.95
	}
	if cell.RAMUsage > 0.85 {
		score *= 0.80
	} else if cell.RAMUsage > 0.70 {
		score *= 0.95
	}

	if reasons == 0 {
		return 1.0
	}
	return clamp(score, 0, 1)
}

// scoreCostEfficiency scores how cost-effective this Cell is relative to the budget.
func (p *Planner) scoreCostEfficiency(cell CellInfo, it *intent.Intent) float64 {
	costPerHour := cell.CostPerHour
	if costPerHour <= 0 {
		costPerHour = p.config.DefaultCostPerHour
	}

	if it == nil || it.Budget == nil || it.Budget.MaxCostUSD <= 0 {
		// No budget constraint: cheaper is better, but no strict cutoff.
		// Scale: $0/hr → 1.0, $1/hr → ~0.5, $2/hr → ~0.33
		return clamp(1.0/(1.0+costPerHour*2), 0, 1)
	}

	budget := it.Budget.MaxCostUSD
	if costPerHour >= budget*1.5 {
		return 0.1
	}
	if costPerHour >= budget {
		return 0.3
	}

	efficiency := 1.0 - (costPerHour / budget)
	return clamp(efficiency, 0, 1)
}

// scoreReliability queries the Execution Genome for provider reliability.
func (p *Planner) scoreReliability(cell CellInfo) float64 {
	if p.rel == nil {
		return 0.5 // neutral default
	}
	rel := p.rel.ProviderReliability(cell.Provider)
	if rel < 0 {
		return 0.5 // unknown provider → neutral
	}
	return clamp(rel, 0, 1)
}

// scoreDataLocality scores whether required data is already on this Cell.
func (p *Planner) scoreDataLocality(cell CellInfo, dataIDs []string) float64 {
	if len(dataIDs) == 0 || p.dlq == nil {
		return 0.5 // no data requirement → neutral
	}

	totalScore := 0.0
	for _, dsID := range dataIDs {
		totalScore += p.dlq.ScoreLocality(dsID, cell.ID)
	}
	if len(dataIDs) == 0 {
		return 0.5
	}
	return clamp(totalScore/float64(len(dataIDs)), 0, 1)
}

// scoreAffinity checks soft affinity/anti-affinity constraints.
// Pinned cells are handled at the Plan() level as a hard filter.
func (p *Planner) scoreAffinity(cell CellInfo, it *intent.Intent) float64 {
	if it == nil || it.Tags == nil {
		return 0.5 // no affinity constraints → neutral
	}

	// Pinned cells are filtered at the Plan level, not scored here.
	// By the time we score, only the pinned cell (if any) should remain.
	if _, ok := it.Tags["pinned_cell"]; ok {
		return 0.5 // already filtered; no extra scoring
	}

	if prov, ok := it.Tags["prefer_provider"]; ok {
		if cell.Provider == prov {
			return 1.0
		}
		return 0.3
	}

	if region, ok := it.Tags["prefer_region"]; ok {
		if cell.Region == region {
			return 1.0
		}
		return 0.2
	}

	return 0.5
}

// ── Constraint Checking ──

// checkConstraints validates that the candidate set can satisfy budget and deadline.
func (p *Planner) checkConstraints(it *intent.Intent, scored []scoredCell) error {
	if it == nil {
		return nil
	}

	// Deadline check runs independently of budget — a past deadline is always a rejection.
	if it.Deadline != nil && !it.Deadline.IsZero() {
		if time.Now().After(*it.Deadline) {
			return fmt.Errorf("deadline %s is in the past", it.Deadline.Format(time.RFC3339))
		}
		available := time.Until(*it.Deadline)
		if available <= 0 {
			return fmt.Errorf("deadline %s has already passed", it.Deadline.Format(time.RFC3339))
		}
	}

	b := it.Budget
	if b == nil {
		return nil
	}

	// Budget check: estimate cost on top candidate
	if b.MaxCostUSD > 0 && len(scored) > 0 {
		best := scored[0]
		hourly := best.info.CostPerHour
		if hourly <= 0 {
			hourly = p.config.DefaultCostPerHour
		}
		estCost := estimateExecutionCost(hourly, 1.0)
		overshoot := estCost / b.MaxCostUSD
		if overshoot > p.config.BudgetOvershootRatio && p.config.BudgetOvershootRatio > 0 {
			return fmt.Errorf(
				"estimated cost $%.2f exceeds budget $%.2f (overshoot ratio %.2f > allowed %.2f)",
				estCost, b.MaxCostUSD, overshoot, p.config.BudgetOvershootRatio,
			)
		}
	}

	// Deadline check
	if it.Deadline != nil && !it.Deadline.IsZero() {
		if time.Now().After(*it.Deadline) {
			return fmt.Errorf("deadline %s is in the past", it.Deadline.Format(time.RFC3339))
		}
		available := time.Until(*it.Deadline)
		if available <= 0 {
			return fmt.Errorf("deadline %s has already passed", it.Deadline.Format(time.RFC3339))
		}
	}

	return nil
}

// ── Plan Building ──

// buildPlan assembles the final execution plan from the scored candidates.
// It assigns the best Cell to each step, preferring to keep all steps on the
// same Cell when possible (locality of execution).
func (p *Planner) buildPlan(it *intent.Intent, scored []scoredCell) *ExecutionPlan {
	var planSteps []AssignedStep

	if it.Plan != nil && len(it.Plan.Steps) > 0 {
		// Multiple steps: assign the best Cell to all steps for locality.
		bestCell := ""
		if len(scored) > 0 {
			bestCell = scored[0].info.ID
		}

		for _, step := range it.Plan.Steps {
			ps := AssignedStep{
				StepID: step.ID,
				Action: step.Action,
				Label:  step.Action,
				CellID: bestCell,
			}
			ps.EstimatedCost = estimateStepCost(step.Action)
			ps.EstimatedTime = estimateStepTime(step.Action)
			planSteps = append(planSteps, ps)
		}
	} else {
		bestCell := ""
		if len(scored) > 0 {
			bestCell = scored[0].info.ID
		}
		planSteps = append(planSteps, AssignedStep{
			StepID:        fmt.Sprintf("%s-exec", it.ID),
			Action:        "execute",
			Label:         it.Label,
			CellID:        bestCell,
			EstimatedCost: 1.00,
			EstimatedTime: 5 * time.Minute,
		})
	}

	totalCost := sumStepCosts(planSteps)
	totalTime := sumStepTimes(planSteps)
	checkpoints := countCheckpoints(planSteps)

	return &ExecutionPlan{
		Steps:       planSteps,
		TotalCost:   totalCost,
		TotalTime:   totalTime,
		Checkpoints: checkpoints,
	}
}

// ── Statistics ──

// Stats returns planner statistics for monitoring and debugging.
func (p *Planner) Stats() map[string]interface{} {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return map[string]interface{}{
		"total_plans":        p.totalPlans,
		"total_rejected":     p.totalRejected,
		"avg_cells_scored":   math.Round(p.avgCellsScored*100) / 100,
		"total_cells_scored": p.totalCellsScored,
		"config": map[string]interface{}{
			"max_candidates":         p.config.MaxCandidates,
			"min_reliability":        p.config.MinReliabilityScore,
			"budget_overshoot_ratio": p.config.BudgetOvershootRatio,
			"allow_fallback":         p.config.AllowFallbackToAnyCell,
			"score_weights":          p.config.ScoreWeights,
		},
	}
}

// ── Helpers ──

func buildStrengths(cap, cost, rel, loc, aff float64) []string {
	var s []string
	if cap >= 0.7 {
		s = append(s, "strong capability fit")
	}
	if cost >= 0.7 {
		s = append(s, "cost-efficient")
	}
	if rel >= 0.7 {
		s = append(s, "high historical reliability")
	}
	if loc >= 0.8 {
		s = append(s, "data already local")
	}
	if aff >= 0.8 {
		s = append(s, "affinity constraints satisfied")
	}
	return s
}

func buildWeaknesses(cap, cost, rel, loc, aff float64) []string {
	var w []string
	if cap < 0.3 {
		w = append(w, "weak capability fit")
	}
	if cost < 0.3 {
		w = append(w, "expensive relative to budget")
	}
	if rel < 0.3 {
		w = append(w, "low historical reliability")
	}
	if loc < 0.3 && loc >= 0 {
		w = append(w, "data not local, may require transfer")
	}
	if aff < 0.3 {
		w = append(w, "affinity constraints not met")
	}
	return w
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

func estimateExecutionCost(hourlyRate float64, estimatedHours float64) float64 {
	return hourlyRate * estimatedHours
}

func estimateStepCost(action string) float64 {
	switch action {
	case "provision":
		return 0.05
	case "execute":
		return 1.00
	case "transfer":
		return 0.10
	case "checkpoint":
		return 0.02
	case "verify":
		return 0.02
	case "cleanup":
		return 0.01
	default:
		return 0.50
	}
}

func estimateStepTime(action string) time.Duration {
	switch action {
	case "provision":
		return 30 * time.Second
	case "execute":
		return 5 * time.Minute
	case "transfer":
		return 2 * time.Minute
	case "checkpoint":
		return 5 * time.Second
	case "verify":
		return 10 * time.Second
	case "cleanup":
		return 5 * time.Second
	default:
		return 1 * time.Minute
	}
}

func sumStepCosts(steps []AssignedStep) float64 {
	total := 0.0
	for _, s := range steps {
		total += s.EstimatedCost
	}
	return total
}

func sumStepTimes(steps []AssignedStep) time.Duration {
	var total time.Duration
	for _, s := range steps {
		total += s.EstimatedTime
	}
	return total
}

func countCheckpoints(steps []AssignedStep) int {
	count := 0
	for _, s := range steps {
		if s.Action == "checkpoint" || s.Action == "verify" {
			count++
		}
	}
	return count
}
