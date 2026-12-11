package optimizer

import "sync/atomic"

// ParamFunc is the global parameter lookup. OnlineOptimizer sets this on init.
// Subsystems call optimizer.Param("name") to read the current best value.
// Safe for concurrent access from any number of goroutines.
var Param atomic.Value // stores func(string) float64

// Get returns the current value of a named optimizer parameter.
// Returns 0 if the parameter doesn't exist or optimizer isn't initialized.
func Get(name string) float64 {
	fn, ok := Param.Load().(func(string) float64)
	if !ok || fn == nil {
		return 0
	}
	return fn(name)
}

// ── Fabric Optimization Domain ──
//
// Each DomainParam defines a real Fabric behavior knob that the optimizer
// tunes based on passively observed metrics. The optimizer samples within
// [Min, Max], evaluates the outcome, and converges on optimal values.

// DomainParam describes one optimizable Fabric parameter.
type DomainParam struct {
	Index       int       `json:"index"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Unit        string    `json:"unit"`
	Min         float64   `json:"min"`
	Max         float64   `json:"max"`
	Default     float64   `json:"default"`
	ApplyFunc   ApplyFunc `json:"-"` // how to apply the value at runtime
}

// ApplyFunc applies a parameter value to the running system.
type ApplyFunc func(domain string, value float64) error

// FabricDomains returns the complete set of optimizable Fabric parameters.
// All domains are real knobs that affect Fabric's runtime behavior.
func FabricDomains() []DomainParam {
	return []DomainParam{
		{
			Index:       0,
			Name:        "transport_path_weight",
			Description: "Weight for path selection: higher = more aggressive path switching",
			Unit:        "ratio",
			Min:         0.05,
			Max:         0.95,
			Default:     0.50,
		},
		{
			Index:       1,
			Name:        "proxy_bandwidth_mbps",
			Description: "Max bandwidth per proxy connection in Mbps",
			Unit:        "Mbps",
			Min:         5.0,
			Max:         500.0,
			Default:     100.0,
		},
		{
			Index:       2,
			Name:        "turbo_parallelism",
			Description: "Parallel chunk count for Turbo downloads",
			Unit:        "chunks",
			Min:         1.0,
			Max:         16.0,
			Default:     4.0,
		},
		{
			Index:       3,
			Name:        "scheduling_migration_cpu_threshold",
			Description: "CPU percent that triggers migration consideration",
			Unit:        "%",
			Min:         50.0,
			Max:         95.0,
			Default:     80.0,
		},
		{
			Index:       4,
			Name:        "heartbeat_timeout_seconds",
			Description: "Seconds without heartbeat before considering RECOVERING",
			Unit:        "s",
			Min:         10.0,
			Max:         120.0,
			Default:     30.0,
		},
		{
			Index:       5,
			Name:        "recovery_window_seconds",
			Description: "Seconds to wait in RECOVERING before declaring CRASHED",
			Unit:        "s",
			Min:         15.0,
			Max:         300.0,
			Default:     60.0,
		},
		{
			Index:       6,
			Name:        "reliability_weight",
			Description: "Reliability scoring weight in scheduler and transport",
			Unit:        "ratio",
			Min:         0.05,
			Max:         0.50,
			Default:     0.25,
		},
		{
			Index:       7,
			Name:        "cache_ttl_seconds",
			Description: "TTL for cached data in distributed memory fabric",
			Unit:        "s",
			Min:         10.0,
			Max:         3600.0,
			Default:     300.0,
		},
	}
}

// DefaultParams returns initial parameter values.
func DefaultParams() map[string]float64 {
	domains := FabricDomains()
	m := make(map[string]float64, len(domains))
	for _, d := range domains {
		m[d.Name] = d.Default
	}
	return m
}
