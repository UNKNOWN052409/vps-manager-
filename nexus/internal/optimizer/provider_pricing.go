package optimizer

import (
	"log"
	"math"
	"sort"
	"sync"
	"time"
)

// ── Provider Pricing Model ──

// ProviderPriceEntry tracks pricing for a specific provider/sku pair.
type ProviderPriceEntry struct {
	Provider   string    `json:"provider"`
	SKU        string    `json:"sku"`
	GPUModel   string    `json:"gpu_model,omitempty"`
	CPUCores   int       `json:"cpu_cores"`
	RAMGB      float64   `json:"ram_gb"`
	VRAMGB     float64   `json:"vram_gb,omitempty"`
	PricePerHr float64   `json:"price_per_hour"`
	Region     string    `json:"region"`
	LastSeen   time.Time `json:"last_seen"`
	Source     string    `json:"source"` // "api", "manual", "inferred"
}

// ProviderPriceModel tracks known pricing across providers and computes
// cost-to-performance scores for placement decisions.
type ProviderPriceModel struct {
	mu      sync.RWMutex
	prices  map[string]*ProviderPriceEntry // key: "provider:sku"
	history []PriceObservation
	maxHist int
}

// PriceObservation records a historical pricing observation for learning.
type PriceObservation struct {
	Provider   string    `json:"provider"`
	SKU        string    `json:"sku"`
	PricePerHr float64   `json:"price_per_hour"`
	ActualCost float64   `json:"actual_cost"` // real cost after billing
	DurationH  float64   `json:"duration_h"`
	WorkloadID string    `json:"workload_id"`
	Timestamp  time.Time `json:"timestamp"`
}

// NewProviderPriceModel creates a provider pricing model.
func NewProviderPriceModel() *ProviderPriceModel {
	return &ProviderPriceModel{
		prices:  make(map[string]*ProviderPriceEntry),
		history: make([]PriceObservation, 0, 1000),
		maxHist: 1000,
	}
}

// RecordPrice adds or updates pricing info for a provider/sku.
func (m *ProviderPriceModel) RecordPrice(entry ProviderPriceEntry) {
	if entry.Provider == "" || entry.SKU == "" {
		return
	}
	key := entry.Provider + ":" + entry.SKU
	entry.LastSeen = time.Now()

	m.mu.Lock()
	m.prices[key] = &entry
	m.mu.Unlock()
}

// RecordObservation records an actual billing observation for learning.
func (m *ProviderPriceModel) RecordObservation(obs PriceObservation) {
	m.mu.Lock()
	m.history = append(m.history, obs)
	if len(m.history) > m.maxHist {
		m.history = m.history[1:]
	}
	m.mu.Unlock()
}

// GetPricing returns pricing for a specific provider+sku.
func (m *ProviderPriceModel) GetPricing(provider, sku string) *ProviderPriceEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.prices[provider+":"+sku]
}

// ListPrices returns all known pricing entries.
func (m *ProviderPriceModel) ListPrices() []ProviderPriceEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ProviderPriceEntry, 0, len(m.prices))
	for _, entry := range m.prices {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].PricePerHr < out[j].PricePerHr
	})
	return out
}

// BestPriceSKU returns the cheapest known SKU meeting minimum requirements.
// Returns ("", "", 0) if nothing matches the requirements.
func (m *ProviderPriceModel) BestPriceSKU(minRAMGB, minVRAMGB float64, minCPUCores int, preferGPU bool) (provider, sku string, pricePerHr float64) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bestProvider := ""
	bestSKU := ""
	bestPrice := math.MaxFloat64

	for _, entry := range m.prices {
		if entry.RAMGB < minRAMGB {
			continue
		}
		if entry.CPUCores < minCPUCores {
			continue
		}
		if minVRAMGB > 0 && entry.VRAMGB < minVRAMGB {
			continue
		}
		if preferGPU && entry.VRAMGB <= 0 {
			continue
		}
		if entry.PricePerHr < bestPrice {
			bestPrice = entry.PricePerHr
			bestProvider = entry.Provider
			bestSKU = entry.SKU
		}
	}

	if bestPrice == math.MaxFloat64 {
		return "", "", 0
	}
	return bestProvider, bestSKU, bestPrice
}

// CostScore returns a 0.0-1.0 cost-effectiveness score for a given price.
// Lower price → higher score. $0 → 1.0, ≥$10/hr → 0.0.
func CostScore(pricePerHr float64) float64 {
	if pricePerHr <= 0 {
		return 1.0
	}
	return math.Max(0.0, 1.0-pricePerHr/10.0)
}

// RelativeCostScore compares a provider's price against the known market.
// Returns 1.0 if it's the cheapest option, 0.0 if it's ≥3x the cheapest.
func (m *ProviderPriceModel) RelativeCostScore(provider, sku string) float64 {
	entry := m.GetPricing(provider, sku)
	if entry == nil {
		return 0.5 // unknown → neutral
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	cheapest := entry.PricePerHr
	for _, e := range m.prices {
		if e.PricePerHr < cheapest {
			cheapest = e.PricePerHr
		}
	}

	if cheapest <= 0 {
		return 1.0
	}

	ratio := entry.PricePerHr / cheapest
	if ratio <= 1.0 {
		return 1.0 // cheapest
	}
	// 1x cheapest → 1.0; 3x cheapest → 0.0
	return math.Max(0.0, 1.0-(ratio-1.0)/2.0)
}

// Stats returns pricing model statistics.
func (m *ProviderPriceModel) Stats() map[string]interface{} {
	m.mu.RLock()
	defer m.mu.RUnlock()

	totalPrices := len(m.prices)
	totalObs := len(m.history)
	avgPrice := 0.0
	providers := make(map[string]bool)

	for _, entry := range m.prices {
		avgPrice += entry.PricePerHr
		providers[entry.Provider] = true
	}
	if totalPrices > 0 {
		avgPrice /= float64(totalPrices)
	}

	return map[string]interface{}{
		"known_prices":       totalPrices,
		"known_providers":    len(providers),
		"observations":       totalObs,
		"average_price_hr":   math.Round(avgPrice*1000) / 1000,
		"cheapest_sku":       "",
		"most_expensive_sku": "",
	}
}

// ── Integration ──

// Global provider pricing model instance.
var globalPriceModel *ProviderPriceModel
var priceModelOnce sync.Once

// GetPriceModel returns the global provider pricing model.
func GetPriceModel() *ProviderPriceModel {
	priceModelOnce.Do(func() {
		globalPriceModel = NewProviderPriceModel()
		// Seed default known provider prices (can be overridden at runtime)
		seedDefaultPrices(globalPriceModel)
	})
	return globalPriceModel
}

// Seed default provider pricing data from well-known providers.
// These are starting estimates; real prices come from API engine at runtime.
func seedDefaultPrices(m *ProviderPriceModel) {
	defaults := []ProviderPriceEntry{
		{Provider: "vast.ai", SKU: "cpu-4", CPUCores: 4, RAMGB: 8, PricePerHr: 0.05, Region: "global", Source: "default"},
		{Provider: "vast.ai", SKU: "gpu-rtx4090", GPUModel: "RTX4090", CPUCores: 8, RAMGB: 32, VRAMGB: 24, PricePerHr: 0.35, Region: "global", Source: "default"},
		{Provider: "vast.ai", SKU: "gpu-a100", GPUModel: "A100", CPUCores: 16, RAMGB: 80, VRAMGB: 40, PricePerHr: 1.20, Region: "global", Source: "default"},
		{Provider: "runpod", SKU: "cpu-4", CPUCores: 4, RAMGB: 16, PricePerHr: 0.08, Region: "global", Source: "default"},
		{Provider: "runpod", SKU: "gpu-rtx4090", GPUModel: "RTX4090", CPUCores: 10, RAMGB: 48, VRAMGB: 24, PricePerHr: 0.42, Region: "global", Source: "default"},
		{Provider: "runpod", SKU: "gpu-a100", GPUModel: "A100", CPUCores: 24, RAMGB: 80, VRAMGB: 40, PricePerHr: 1.50, Region: "global", Source: "default"},
		{Provider: "tensordock", SKU: "cpu-4", CPUCores: 4, RAMGB: 8, PricePerHr: 0.04, Region: "global", Source: "default"},
		{Provider: "tensordock", SKU: "gpu-rtx4090", GPUModel: "RTX4090", CPUCores: 8, RAMGB: 32, VRAMGB: 24, PricePerHr: 0.30, Region: "global", Source: "default"},
		{Provider: "salad", SKU: "cpu-4", CPUCores: 4, RAMGB: 8, PricePerHr: 0.06, Region: "global", Source: "default"},
		{Provider: "salad", SKU: "gpu-rtx4090", GPUModel: "RTX4090", CPUCores: 8, RAMGB: 32, VRAMGB: 24, PricePerHr: 0.38, Region: "global", Source: "default"},
		{Provider: "puget", SKU: "cpu-4", CPUCores: 4, RAMGB: 8, PricePerHr: 0.07, Region: "global", Source: "default"},
		{Provider: "gcp", SKU: "n1-standard-4", CPUCores: 4, RAMGB: 15, PricePerHr: 0.19, Region: "us-central1", Source: "default"},
		{Provider: "aws", SKU: "t3.medium", CPUCores: 2, RAMGB: 4, PricePerHr: 0.04, Region: "us-east-1", Source: "default"},
		{Provider: "aws", SKU: "g4dn.xlarge", GPUModel: "T4", CPUCores: 4, RAMGB: 16, VRAMGB: 16, PricePerHr: 0.53, Region: "us-east-1", Source: "default"},
		{Provider: "azure", SKU: "Standard_NC6s_v3", GPUModel: "V100", CPUCores: 6, RAMGB: 112, VRAMGB: 16, PricePerHr: 3.00, Region: "eastus", Source: "default"},
	}

	for _, entry := range defaults {
		m.RecordPrice(entry)
	}
	log.Printf("[PriceModel] Seeded %d default provider prices", len(defaults))
}

// ── PriceProvider Interface ──

// PriceProvider is the interface for live pricing data sources.
// Each deca engine (Vast.ai, RunPod, etc.) can implement this.
type PriceProvider interface {
	FetchPrices() ([]ProviderPriceEntry, error)
}
