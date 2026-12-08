package capability

import (
	"math"
	"testing"
	"testing/quick"
	"time"

	"github.com/omega-vps/protocol"
)

func testCapacity(at time.Time, cpu, total, available int64) *protocol.CapacityEnvelope {
	bound := func(value int64) protocol.CapacityBound {
		return protocol.CapacityBound{State: protocol.CapacityMeasured, UpperBound: &value, Sources: []string{"test_probe"}}
	}
	return &protocol.CapacityEnvelope{AtUnixMS: at.UnixMilli(), Scope: protocol.CapacityScopeVisible,
		CPUMillicores: bound(cpu), MemoryTotalBytes: bound(total), MemoryAvailableBytes: bound(available)}
}

func TestSetCapacityEnvelopeUnitsZeroAndOwnership(t *testing.T) {
	at := time.Now().Add(-time.Second).Truncate(time.Millisecond)
	envelope := testCapacity(at, 250, 2<<30, 1<<30)
	envelope.CPUMillicores.State = protocol.CapacityUnknown
	envelope.CPUMillicores.Uncertainty = []protocol.CapacityUncertainty{protocol.CapacityHiddenAncestors}
	envelope.Limitations = []string{"visible scope only"}
	cs := NewCapabilitySet("n")
	cs.SetCapacityEnvelope(envelope)
	cpu, ok := cs.Get(CapCPUCores)
	if !ok || cpu.Value != .25 || cpu.Unit != "cores" || cpu.Source != CapacitySourceVisibleBestEffort || !cpu.Updated.Equal(at) {
		t.Fatalf("fractional CPU observation lost: %+v, present=%v", cpu, ok)
	}
	ram, ok := cs.Get(CapRAMGB)
	if !ok || ram.Value != 2 || ram.Unit != "GiB" || !ram.Updated.Equal(at) {
		t.Fatalf("RAM units/timestamp lost: %+v", ram)
	}
	*envelope.CPUMillicores.UpperBound = 999000
	envelope.CPUMillicores.Uncertainty[0] = protocol.CapacityUnsupported
	envelope.Limitations[0] = "mutated"
	copy := cs.CapacityEnvelope()
	if *copy.CPUMillicores.UpperBound != 250 || copy.CPUMillicores.Uncertainty[0] != protocol.CapacityHiddenAncestors || copy.Limitations[0] != "visible scope only" || copy.AtUnixMS != at.UnixMilli() {
		t.Fatal("input alias or uncertainty/timestamp loss")
	}
	*copy.MemoryTotalBytes.UpperBound = 0
	if *cs.CapacityEnvelope().MemoryTotalBytes.UpperBound != 2<<30 {
		t.Fatal("getter exposed owned pointer")
	}
	cs.SetCapacityEnvelope(testCapacity(at, 0, 0, 0))
	for _, name := range []string{CapCPUCores, CapRAMGB} {
		if got, present := cs.Get(name); !present || got.Value != 0 {
			t.Fatalf("known zero must remain present: %s %+v %v", name, got, present)
		}
	}
	if CheckResourceRequirements(cs.CapacityEnvelope(), .001, 0, time.Now()) == nil {
		t.Fatal("known zero admitted positive CPU")
	}
}

func TestSetCapacityEnvelopeInvalidNeverFallsBack(t *testing.T) {
	for _, tc := range []struct {
		name  string
		alter func(*protocol.CapacityEnvelope)
	}{
		{"expired", func(e *protocol.CapacityEnvelope) {
			e.AtUnixMS = time.Now().Add(-ObservationMaxAge - time.Second).UnixMilli()
		}},
		{"future", func(e *protocol.CapacityEnvelope) {
			e.AtUnixMS = time.Now().Add(ObservationFutureSkew + time.Second).UnixMilli()
		}},
		{"missing_time", func(e *protocol.CapacityEnvelope) { e.AtUnixMS = 0 }},
		{"incomplete", func(e *protocol.CapacityEnvelope) {
			e.CPUMillicores.Uncertainty = []protocol.CapacityUncertainty{protocol.CapacityIncompleteSample}
			e.MemoryTotalBytes.UpperBound = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs := NewCapabilitySet("n")
			cs.Set(CapCPUCores, TypeCompute, 999, "cores", "declared")
			cs.Set(CapRAMGB, TypeMemory, 999, "GiB", "declared")
			e := testCapacity(time.Now(), 4000, 8<<30, 8<<30)
			tc.alter(e)
			cs.SetCapacityEnvelope(e)
			cs.Set(CapCPUCores, TypeCompute, 999, "cores", "declared")
			cs.Set(CapRAMGB, TypeMemory, 999, "GiB", "declared")
			for _, name := range []string{CapCPUCores, CapRAMGB} {
				if value, ok := cs.Get(name); ok {
					t.Fatalf("invalid typed evidence fell back: %s %+v", name, value)
				}
			}
			if cs.CapacityEnvelope().AtUnixMS != e.AtUnixMS {
				t.Fatal("original timestamp replaced")
			}
		})
	}
}

func TestCheckResourceRequirementsFailsClosed(t *testing.T) {
	now := time.Now()
	e := testCapacity(now, 500, 8<<30, 1<<30)
	for _, tc := range []struct {
		name     string
		envelope *protocol.CapacityEnvelope
		cpu, ram float64
		want     bool
	}{
		{"sufficient", e, .5, 1, true}, {"no_request", nil, 0, 0, true},
		{"missing", nil, .1, 0, false}, {"CPU_short", e, .501, 0, false},
		{"headroom_short", e, 0, 1.01, false}, {"NaN", e, math.NaN(), 0, false},
		{"infinity", e, 0, math.Inf(1), false}, {"negative", e, -.1, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CheckResourceRequirements(tc.envelope, tc.cpu, tc.ram, now) == nil; got != tc.want {
				t.Fatalf("eligible=%v want=%v", got, tc.want)
			}
		})
	}
	if CheckResourceRequirements(e, .1, 0, now.Add(ObservationMaxAge+time.Second)) == nil {
		t.Fatal("cached bound did not expire at use time")
	}
}

func TestCapacityPositiveRequirementProperty(t *testing.T) {
	now := time.Now()
	property := func(cpu, memory uint16) bool {
		e := testCapacity(now, int64(cpu), int64(memory)<<20, int64(memory)<<20)
		return CheckResourceRequirements(e, float64(cpu)/1000+.001, 0, now) != nil &&
			CheckResourceRequirements(e, 0, float64(memory)/1024+1.0/1024, now) != nil
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

func TestObservationFreshBoundaries(t *testing.T) {
	now := time.UnixMilli(1800000000000)
	for _, tc := range []struct {
		at   time.Time
		want bool
	}{
		{now.Add(-ObservationMaxAge), true}, {now.Add(ObservationFutureSkew), true},
		{now.Add(-ObservationMaxAge - time.Millisecond), false}, {now.Add(ObservationFutureSkew + time.Millisecond), false},
		{time.Time{}, false}, {time.UnixMilli(0), false},
	} {
		if got := ObservationFresh(tc.at, now); got != tc.want {
			t.Fatalf("at=%v fresh=%v want=%v", tc.at, got, tc.want)
		}
	}
}

func TestCapacityDimensionsRemainIndependent(t *testing.T) {
	cs := NewCapabilitySet("n")
	e := testCapacity(time.Now(), 1000, 4<<30, 4<<30)
	e.CPUMillicores.UpperBound = nil
	cs.SetCapacityEnvelope(e)
	if _, ok := cs.Get(CapCPUCores); ok {
		t.Fatal("missing CPU became known")
	}
	if ram, ok := cs.Get(CapRAMGB); !ok || ram.Value != 4 {
		t.Fatal("independent known RAM was lost")
	}
	cs.SetCapacityEnvelope(nil)
	if cs.CapacityEnvelope() != nil {
		t.Fatal("nil did not withdraw previous envelope")
	}
	if _, ok := cs.Get(CapRAMGB); ok {
		t.Fatal("nil retained previous RAM")
	}
}
