package cognitive

import (
	"fmt"
	"testing"
)

func BenchmarkPlan(b *testing.B) {
	sched := NewScheduler()

	cells := make([]CellView, 200)
	for i := 0; i < 200; i++ {
		model := ""
		vram := 0.0
		if i%5 == 0 {
			model = "A100"
			vram = 80
		} else if i%7 == 0 {
			model = "RTX4090"
			vram = 24
		}
		cells[i] = CellView{
			ID:                    fmt.Sprintf("cell-%d", i),
			CPUAvailable:          float64(i%100) / 100.0,
			RAMAvailableGB:        float64(32 + i%64),
			GPUModel:              model,
			VRAMGB:                vram,
			CostPerHour:           0.05 + float64(i%20)*0.01,
			UptimePct:             99.0 + float64(i%50),
			WorkloadScore:         0.5 + float64(i%50)/100.0,
			PassiveBandwidthScore: 0.7,
			PassiveLatencyScore:   0.8,
		}
	}

	constraints := Constraints{
		WorkloadType: "bench-workload",
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		plans := sched.Plan("bench-workload", constraints, cells)
		if len(plans) == 0 {
			b.Fatal("expected at least one plan")
		}
	}
}

func BenchmarkPlanNoGPU(b *testing.B) {
	sched := NewScheduler()

	cells := make([]CellView, 200)
	for i := 0; i < 200; i++ {
		cells[i] = CellView{
			ID:                    fmt.Sprintf("cell-%d", i),
			CPUAvailable:          float64(i%100) / 100.0,
			RAMAvailableGB:        float64(16 + i%32),
			CostPerHour:           0.03 + float64(i%20)*0.01,
			UptimePct:             99.0,
			WorkloadScore:         0.5,
			PassiveBandwidthScore: 0.7,
			PassiveLatencyScore:   0.8,
		}
	}

	constraints := Constraints{
		WorkloadType: "bench-cpu-workload",
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		plans := sched.Plan("bench-cpu-workload", constraints, cells)
		if len(plans) == 0 {
			b.Fatal("expected at least one plan")
		}
	}
}

func BenchmarkRecordOutcome(b *testing.B) {
	sched := NewScheduler()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sched.RecordOutcome(
			fmt.Sprintf("plan-%d", i%100),
			fmt.Sprintf("cell-%d", i%50),
			0.05,
			5000,
			i%10 != 0,
		)
	}
}
