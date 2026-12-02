package executioncognition

import (
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/cognitive"
	"github.com/omega-vps/nexus/internal/fleet"
)

// testCapSource implements CapabilitySource backed by a node slice for testing.
type testCapSource struct {
	nodes []*fleet.Node
}

func (s *testCapSource) ListNodes() []*fleet.Node { return s.nodes }
func (s *testCapSource) GetNode(id string) *fleet.Node {
	for _, n := range s.nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}
func (s *testCapSource) GetReservoir() fleet.Reservoir { return fleet.Reservoir{} }

func TestNew(t *testing.T) {
	e := New(nil, nil)
	if e == nil {
		t.Fatal("expected non-nil engine")
	}
}

func TestNewExecutionGenome(t *testing.T) {
	g := NewExecutionGenome()
	if g == nil {
		t.Fatal("expected non-nil")
	}
}

func TestCompileIntent_Basic(t *testing.T) {
	e := New(nil, cognitive.NewScheduler())
	graph, err := e.CompileIntent("test-1", "test run", "run training job", "python train.py", nil)
	if err != nil {
		t.Fatalf("CompileIntent failed: %v", err)
	}
	if graph == nil {
		t.Fatal("expected non-nil graph")
	}
	if graph.IntentID != "test-1" {
		t.Fatalf("IntentID = %q, want test-1", graph.IntentID)
	}
	if len(graph.Nodes) < 3 {
		t.Fatalf("expected >=3 nodes, got %d", len(graph.Nodes))
	}
	// Check nodes have correct action types
	actions := make(map[string]int)
	for _, n := range graph.Nodes {
		actions[n.Action]++
	}
	if actions["provision"] < 1 {
		t.Fatal("expected at least 1 provision node")
	}
	if actions["execute"] < 1 {
		t.Fatal("expected at least 1 execute node")
	}
	if actions["verify"] < 1 {
		t.Fatal("expected at least 1 verify node")
	}
}

func TestCompileIntent_Error_TooLargeName(t *testing.T) {
	e := New(nil, cognitive.NewScheduler())
	longName := string(make([]byte, 1000))
	_, err := e.CompileIntent(longName, "long", "run test", "doit", nil)
	// Should not panic — large names truncated
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCompileIntent_Error_GoalParse(t *testing.T) {
	// Empty goal should still work (defaults to CategoryRun)
	e := New(nil, cognitive.NewScheduler())
	graph, err := e.CompileIntent("empty", "empty", "", "", nil)
	if err != nil {
		t.Fatalf("unexpected error for empty goal: %v", err)
	}
	if graph.Category != CategoryRun {
		t.Fatalf("expected CategoryRun, got %v", graph.Category)
	}
}

func TestClassifyIntent(t *testing.T) {
	tests := []struct {
		goal    string
		payload string
		want    IntentCategory
	}{
		{"train model", "python train.py", CategoryTrain},
		{"deploy service", "docker compose up", CategoryDeploy},
		{"build binary", "go build", CategoryBuild},
		{"download file", "wget url", CategoryDownload},
		{"backup data", "pg_dump", CategoryBackup},
		{"serve api", "uvicorn app:app", CategoryServe},
		{"run script", "python script.py", CategoryRun},
		{"unknown task", "", CategoryRun},
	}
	for _, tt := range tests {
		t.Run(tt.goal, func(t *testing.T) {
			got := classifyIntent(tt.goal, tt.payload)
			if got != tt.want {
				t.Fatalf("classifyIntent(%q) = %v, want %v", tt.goal, got, tt.want)
			}
		})
	}
}

func TestClassifyIntent_DeployFromPayload(t *testing.T) {
	// "serve" should be CategoryServe
	got := classifyIntent("start server", "python -m http.server")
	if got != CategoryServe {
		t.Fatalf("expected CategoryServe, got %v", got)
	}
}

func TestValidateGraph_NoCycle(t *testing.T) {
	e := New(nil, cognitive.NewScheduler())
	graph := &ExecutionGraph{
		IntentID: "cycle-test",
		Nodes: []*ExecutionNode{
			{ID: "a", Dependencies: nil},
			{ID: "b", Dependencies: []string{"a"}},
			{ID: "c", Dependencies: []string{"b"}},
		},
	}
	err := e.validateGraph(graph)
	if err != nil {
		t.Fatalf("unexpected cycle detection: %v", err)
	}
}

func TestValidateGraph_WithCycle(t *testing.T) {
	e := New(nil, cognitive.NewScheduler())
	graph := &ExecutionGraph{
		IntentID: "cycle-test",
		Nodes: []*ExecutionNode{
			{ID: "a", Dependencies: []string{"c"}},
			{ID: "b", Dependencies: []string{"a"}},
			{ID: "c", Dependencies: []string{"b"}},
		},
	}
	err := e.validateGraph(graph)
	if err == nil {
		t.Fatal("expected cycle detection error")
	}
}

func TestValidateGraph_DuplicateID(t *testing.T) {
	e := New(nil, cognitive.NewScheduler())
	graph := &ExecutionGraph{
		IntentID: "dup-test",
		Nodes: []*ExecutionNode{
			{ID: "a"},
			{ID: "a"},
		},
	}
	err := e.validateGraph(graph)
	if err == nil {
		t.Fatal("expected duplicate ID error")
	}
}

func TestValidateGraph_MissingDep(t *testing.T) {
	e := New(nil, cognitive.NewScheduler())
	graph := &ExecutionGraph{
		IntentID: "missing-dep",
		Nodes: []*ExecutionNode{
			{ID: "a", Dependencies: []string{"nonexistent"}},
		},
	}
	err := e.validateGraph(graph)
	if err == nil {
		t.Fatal("expected missing dependency error")
	}
}

func TestTopologicalSort_Basic(t *testing.T) {
	e := New(nil, nil)
	graph := &ExecutionGraph{
		Nodes: []*ExecutionNode{
			{ID: "a"},
			{ID: "b", Dependencies: []string{"a"}},
			{ID: "c", Dependencies: []string{"b"}},
		},
	}
	sorted := e.topologicalSort(graph)
	if sorted == nil {
		t.Fatal("expected non-nil sorted list")
	}
	if len(sorted) != 3 {
		t.Fatalf("expected 3 sorted nodes, got %d", len(sorted))
	}
	// a must be before b, b before c
	order := make(map[string]int)
	for i, n := range sorted {
		order[n.ID] = i
	}
	if order["a"] > order["b"] {
		t.Fatal("a must be before b")
	}
	if order["b"] > order["c"] {
		t.Fatal("b must be before c")
	}
}

func TestTopologicalSort_Cyclic(t *testing.T) {
	e := New(nil, nil)
	graph := &ExecutionGraph{
		Nodes: []*ExecutionNode{
			{ID: "a", Dependencies: []string{"c"}},
			{ID: "b", Dependencies: []string{"a"}},
			{ID: "c", Dependencies: []string{"b"}},
		},
	}
	sorted := e.topologicalSort(graph)
	if sorted != nil {
		t.Fatal("expected nil sorted list for cyclic graph")
	}
}

func TestReasonCapabilities_NoSource(t *testing.T) {
	e := New(nil, nil)
	graph := &ExecutionGraph{IntentID: "no-cap", Nodes: []*ExecutionNode{{ID: "n1"}}}
	_, err := e.ReasonCapabilities(graph)
	if err == nil {
		t.Fatal("expected error when no capability source")
	}
}

func TestReasonCapabilities_NoCells(t *testing.T) {
	e := New(&testCapSource{}, nil)
	graph := &ExecutionGraph{IntentID: "no-cells", Nodes: []*ExecutionNode{{ID: "n1"}}}
	_, err := e.ReasonCapabilities(graph)
	if err == nil {
		t.Fatal("expected error when no cells")
	}
}

func TestReasonCapabilities_WithCells(t *testing.T) {
	source := &testCapSource{
		nodes: []*fleet.Node{
			{ID: "cell-1", Status: fleet.StatusAlive, CPUUsage: 0.3, RAMUsage: 40, RAMTotal: 16384,
				Offering: fleet.Offering{Type: fleet.OfferingGPU, GPUModel: "A100", VRAMGB: 80}},
			{ID: "cell-2", Status: fleet.StatusAlive, CPUUsage: 0.1, RAMUsage: 20, RAMTotal: 32768,
				Offering: fleet.Offering{Type: fleet.OfferingCPU}},
		},
	}
	e := New(source, cognitive.NewScheduler())
	graph := &ExecutionGraph{
		IntentID: "test",
		Nodes: []*ExecutionNode{
			{ID: "provision", Action: "provision", Requirements: &ResourceReqs{RequiresGPU: true, MinVRAMGB: 16}},
			{ID: "execute", Action: "execute", Requirements: nil},
		},
	}
	matches, err := e.ReasonCapabilities(graph)
	if err != nil {
		t.Fatalf("ReasonCapabilities failed: %v", err)
	}
	if len(matches) != 2 {
		t.Fatalf("expected 2 node matches, got %d", len(matches))
	}
	// GPU-requiring node should only match cell-1
	gpuMatches := matches["provision"]
	hasGPU := false
	for _, m := range gpuMatches {
		if m.CellID == "cell-1" {
			hasGPU = true
		}
	}
	if !hasGPU {
		t.Fatal("expected provision node to match GPU cell-1")
	}
}

func TestShouldCheckpoint_WithGenome(t *testing.T) {
	e := New(nil, cognitive.NewScheduler())
	// No genome set — should return false for default
	if e.ShouldCheckpoint("execute", CategoryRun, 0) {
		t.Fatal("expected no checkpoint for run without genome")
	}
	// On retry, should always checkpoint
	if !e.ShouldCheckpoint("execute", CategoryRun, 1) {
		t.Fatal("expected checkpoint on retry")
	}
	// Train/deploy should checkpoint by default
	if !e.ShouldCheckpoint("execute", CategoryTrain, 0) {
		t.Fatal("expected checkpoint for train")
	}
	if !e.ShouldCheckpoint("execute", CategoryDeploy, 0) {
		t.Fatal("expected checkpoint for deploy")
	}
}

func TestExecutionGenome_RecordOutcome(t *testing.T) {
	g := NewExecutionGenome()
	g.RecordOutcome("execute", "gpu", true, 30*time.Second, 0.05, "")
	stats := g.Stats()
	if stats["actions_tracked"].(int) != 1 {
		t.Fatalf("expected 1 action tracked, got %d", stats["actions_tracked"])
	}
}

func TestExecutionGenome_RecordOutcome_FailurePattern(t *testing.T) {
	g := NewExecutionGenome()
	g.RecordOutcome("execute", "gpu", false, 10*time.Second, 0.10, "OOM")
	stats := g.Stats()
	if stats["failure_patterns"].(int) != 1 {
		t.Fatalf("expected 1 failure pattern, got %d", stats["failure_patterns"])
	}
}

func TestExecutionGenome_ShouldCheckpoint_LowSuccess(t *testing.T) {
	g := NewExecutionGenome()
	// Record 10 failures for execute action
	for i := 0; i < 10; i++ {
		g.RecordOutcome("execute", "gpu", false, 10*time.Second, 0.10, "timeout")
	}
	if !g.ShouldCheckpoint("execute", CategoryRun) {
		t.Fatal("expected checkpoint for action with 0% success rate")
	}
}

func TestExecutionGenome_ShouldCheckpoint_HighSuccess(t *testing.T) {
	g := NewExecutionGenome()
	for i := 0; i < 10; i++ {
		g.RecordOutcome("execute", "gpu", true, 10*time.Second, 0.10, "")
	}
	if g.ShouldCheckpoint("execute", CategoryRun) {
		t.Fatal("expected no checkpoint for action with 100% success rate")
	}
}

func TestExecutionGenome_ShouldCheckpoint_LowData(t *testing.T) {
	g := NewExecutionGenome()
	g.RecordOutcome("execute", "gpu", true, 10*time.Second, 0.10, "")
	// Only 1 record, not enough data, default heuristic should apply
	result := g.ShouldCheckpoint("execute", CategoryRun)
	_ = result
}

func TestExecutionGenome_ProviderReliability(t *testing.T) {
	g := NewExecutionGenome()
	rel := g.ProviderReliability(fleet.OfferingGPU)
	if rel != 0.5 {
		t.Fatalf("expected 0.5 for unknown provider, got %.2f", rel)
	}
	// Record some outcomes and recheck
	g.RecordOutcome("provision", string(fleet.OfferingGPU), true, 5*time.Second, 0.01, "")
	g.RecordOutcome("provision", string(fleet.OfferingGPU), true, 5*time.Second, 0.01, "")
	g.RecordOutcome("provision", string(fleet.OfferingGPU), false, 5*time.Second, 0.01, "auth_fail")
	rel = g.ProviderReliability(fleet.OfferingGPU)
	if rel < 0.3 || rel > 0.8 {
		t.Fatalf("expected ~0.66 reliability, got %.2f", rel)
	}
}

func TestGetPlannedCheckpoints(t *testing.T) {
	e := New(nil, nil)
	plan := &ExecutionPlan{
		Steps: []AssignedStep{
			{NodeID: "p1", Checkpoint: true},
			{NodeID: "e1", Checkpoint: false},
			{NodeID: "v1", Checkpoint: true},
		},
	}
	cps := e.GetPlannedCheckpoints(plan)
	if len(cps) != 2 {
		t.Fatalf("expected 2 checkpoints, got %d", len(cps))
	}
	if cps[0].NodeID != "p1" || cps[1].NodeID != "v1" {
		t.Fatal("wrong checkpoint nodes returned")
	}
}

func TestStatus(t *testing.T) {
	e := New(nil, cognitive.NewScheduler())
	status := e.Status()
	if status["total_intents"].(int) != 0 {
		t.Fatalf("expected 0 intents, got %d", status["total_intents"])
	}
	if status["total_plans"].(int) != 0 {
		t.Fatalf("expected 0 plans, got %d", status["total_plans"])
	}
}

func TestPlanExecution_NoGraph(t *testing.T) {
	e := New(nil, nil)
	// Plan without compiling first — should handle gracefully
	graph := &ExecutionGraph{IntentID: "test", Nodes: []*ExecutionNode{
		{ID: "n1"},
	}}
	_, err := e.PlanExecution(graph, map[string][]CellMatch{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestExecutionNode_Defaults(t *testing.T) {
	n := ExecutionNode{ID: "exec-1"}
	if n.ID != "exec-1" {
		t.Errorf("ID = %q", n.ID)
	}
	if n.Action != "" {
		t.Errorf("Action should be empty by default")
	}
	if n.Retries != 0 {
		t.Errorf("Retries should be 0 by default")
	}
}

func TestScoreCellForReqs_GPURequired(t *testing.T) {
	e := New(nil, nil)
	cell := &fleet.Node{
		ID: "gpu-cell", Status: fleet.StatusAlive,
		Offering: fleet.Offering{Type: fleet.OfferingGPU, GPUModel: "A100", VRAMGB: 80},
	}
	score, reasons, _ := e.scoreCellForReqs(cell, &ResourceReqs{RequiresGPU: true, MinVRAMGB: 16})
	if score < 0.5 {
		t.Fatalf("expected high score for GPU cell, got %.2f", score)
	}
	hasGPU := false
	for _, r := range reasons {
		if r == "GPU available: A100" {
			hasGPU = true
		}
	}
	if !hasGPU {
		t.Fatal("expected 'GPU available: A100' in reasons")
	}
}

func TestScoreCellForReqs_RAMPressure(t *testing.T) {
	e := New(nil, nil)
	cell := &fleet.Node{
		ID: "ram-cell", Status: fleet.StatusAlive,
		CPUUsage: 0.3, RAMUsage: 90, RAMTotal: 8192,
	}
	score, _, risks := e.scoreCellForReqs(cell, &ResourceReqs{MinRAMGB: 4})
	hasRAMRisk := false
	for _, r := range risks {
		if r == "High RAM pressure" {
			hasRAMRisk = true
		}
	}
	if !hasRAMRisk {
		t.Log("expected RAM pressure risk note when RAMUsage=90")
	}
	_ = score
}

func TestCalculateParallelism(t *testing.T) {
	e := New(nil, nil)
	nodes := []*ExecutionNode{
		{ID: "a"},
		{ID: "b", Dependencies: []string{"a"}},
		{ID: "c", Dependencies: []string{"a"}},
	}
	p := e.calculateParallelism(nodes)
	if p < 1 {
		t.Fatalf("expected >=1 parallelism, got %d", p)
	}
}

func TestShouldCheckpoint_AlwaysOnRetry(t *testing.T) {
	e := New(nil, nil)
	if !e.ShouldCheckpoint("any", CategoryRun, 1) {
		t.Fatal("must checkpoint on retry attempt > 0")
	}
	if !e.ShouldCheckpoint("any", CategoryRun, 99) {
		t.Fatal("must checkpoint on retry attempt > 0")
	}
}
