package capability

import (
	"math"
	"testing"
	"testing/quick"
	"time"
)

func TestGraphPositiveMinimaCannotBeAveragedAway(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name    string
		cpu     int64
		missing bool
	}{
		{"zero", 0, false}, {"insufficient", 1000, false}, {"missing", 4000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGraph()
			cs := NewCapabilitySet("n")
			e := testCapacity(now, tc.cpu, 16<<30, 16<<30)
			if tc.missing {
				e.CPUMillicores.UpperBound = nil
			}
			cs.SetCapacityEnvelope(e)
			g.RegisterNode(cs)
			req := WorkloadRequirements{Requirements: []Requirement{
				{Capability: CapCPUCores, MinValue: 4, Weight: 0},
				{Capability: CapRAMGB, MinValue: 1, Weight: 1},
			}}
			if got := g.FindCandidatesAt(req, now); len(got) != 0 {
				t.Fatalf("hard CPU minimum rescued by RAM/weight: %+v", got)
			}
		})
	}
}

func TestGraphMissingOptionalEvidenceKeepsDenominator(t *testing.T) {
	g := NewGraph()
	cs := NewCapabilitySet("n")
	cs.Set("present", TypeCompute, 1, "", "test")
	g.RegisterNode(cs)
	got := g.FindCandidates(WorkloadRequirements{Requirements: []Requirement{
		{Capability: "present", IdealValue: 1, Weight: 1},
		{Capability: "missing", IdealValue: 1, Weight: 1},
	}})
	if len(got) != 1 || got[0].Score != .5 {
		t.Fatalf("missing evidence inflated score: %+v", got)
	}
}

func TestGraphOriginalTimeAndCloneOwnership(t *testing.T) {
	now := time.Now()
	g := NewGraph()
	cs := NewCapabilitySet("n")
	cs.SetCapacityEnvelope(testCapacity(now, 1000, 4<<30, 4<<30))
	g.RegisterNode(cs)
	cs.SetCapacityEnvelope(testCapacity(now, 0, 0, 0))
	if value, _ := g.GetNode("n").Get(CapCPUCores); value.Value != 1 {
		t.Fatal("registration kept caller alias")
	}
	got := g.GetNode("n")
	got.SetCapacityEnvelope(testCapacity(now, 0, 0, 0))
	g.AllNodes()[0].Remove(CapRAMGB)
	if value, _ := g.GetNode("n").Get(CapCPUCores); value.Value != 1 {
		t.Fatal("getter kept graph alias")
	}
	if _, ok := g.GetNode("n").Get(CapRAMGB); !ok {
		t.Fatal("AllNodes exposed graph alias")
	}
	req := WorkloadRequirements{Requirements: []Requirement{{Capability: CapCPUCores, MinValue: .25, Weight: 1}}}
	if len(g.FindCandidatesAt(req, now)) != 1 {
		t.Fatal("fresh fractional minimum should fit")
	}
	if len(g.FindCandidatesAt(req, now.Add(ObservationMaxAge+time.Second))) != 0 {
		t.Fatal("cached observation did not expire")
	}
	g.SetNodeLiveness(func(string) bool { return false })
	if len(g.FindCandidatesAt(req, now)) != 0 {
		t.Fatal("authoritative dead node remained candidate")
	}
	g.SetNodeLiveness(nil)
	cs = NewCapabilitySet("old")
	cs.SetObserved("vram", TypeCompute, 80, "GB", "probe", now.Add(-ObservationMaxAge-time.Second))
	g.UpdateNode(cs)
	if len(g.FindCandidatesAt(WorkloadRequirements{Requirements: []Requirement{{Capability: "vram", MinValue: 1, Weight: 1}}}, now)) != 0 {
		t.Fatal("registration refreshed original sample time")
	}
}

func TestGraphInvalidNumbersRejected(t *testing.T) {
	for _, invalid := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1} {
		g := NewGraph()
		cs := NewCapabilitySet("n")
		cs.Set("x", TypeCompute, invalid, "", "probe")
		g.RegisterNode(cs)
		if len(g.FindCandidates(WorkloadRequirements{Requirements: []Requirement{{Capability: "x", MinValue: 1, Weight: 1}}})) != 0 {
			t.Fatal("invalid capability admitted")
		}
		cs.Set("x", TypeCompute, 2, "", "probe")
		g.UpdateNode(cs)
		for _, req := range []Requirement{
			{Capability: "x", MinValue: invalid, Weight: 1},
			{Capability: "x", MinValue: 1, IdealValue: invalid, Weight: 1},
			{Capability: "x", MinValue: 1, Weight: invalid},
		} {
			if len(g.FindCandidates(WorkloadRequirements{Requirements: []Requirement{req}})) != 0 {
				t.Fatal("invalid requirement admitted")
			}
		}
	}
}

func TestGraphMinimumDominatesRankingProperty(t *testing.T) {
	now := time.Now()
	property := func(available, extra uint16) bool {
		g := NewGraph()
		cs := NewCapabilitySet("n")
		cs.SetObserved("required", TypeCompute, float64(available), "", "probe", now)
		cs.SetObserved("bonus", TypeCompute, float64(extra), "", "probe", now)
		g.RegisterNode(cs)
		req := WorkloadRequirements{Requirements: []Requirement{
			{Capability: "required", MinValue: float64(available) + 1, Weight: 0},
			{Capability: "bonus", Weight: 1},
		}}
		return len(g.FindCandidatesAt(req, now)) == 0
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}
