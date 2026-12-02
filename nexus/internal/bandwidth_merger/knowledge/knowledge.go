// Package knowledge implements the Knowledge Engine (Roadmap Part 7 backlog).
//
// Merged components per roadmap §13:
//   Device Profiles + Confidence Engine + Trend Engine + Warm Start
//   + Capability Cache + Failure Database + Rollback Memory
//
// Design rules:
//   - Observe everything. Store almost nothing. Learn continuously. Forget automatically.
//   - No AI, no ML. Pure deterministic statistics.
//   - Small database. Maximum value.
//   - Every session must improve future sessions.
//   - Profiles expire. Everything cleans itself.
package knowledge

import (
	"math"
	"sort"
	"sync"
	"time"
)

// ── Constants ──

const (
	// DefaultProfileTTL is how long a device profile remains valid.
	DefaultProfileTTL = 7 * 24 * time.Hour // 7 days

	// MaxProfiles limits the number of stored device profiles.
	MaxProfiles = 100

	// MaxFailureRecords limits stored failure records.
	MaxFailureRecords = 1000

	// TrendWindowSamples is how many samples to keep for trend calculation.
	TrendWindowSamples = 20

	// ConfidenceChangeRate controls how fast confidence changes (0-1, lower = slower).
	ConfidenceChangeRate = 0.1
)

// ── Device Classes ──

type CPUClass int

const (
	CPUUnknown   CPUClass = 0
	CPULow       CPUClass = 1
	CPUMedium    CPUClass = 2
	CPUHigh      CPUClass = 3
	CPUExtreme   CPUClass = 4
)

func (c CPUClass) String() string {
	switch c {
	case CPULow:
		return "low"
	case CPUMedium:
		return "medium"
	case CPUHigh:
		return "high"
	case CPUExtreme:
		return "extreme"
	default:
		return "unknown"
	}
}

type MemoryClass int

const (
	MemUnknown MemoryClass = 0
	MemLow     MemoryClass = 1
	MemMedium  MemoryClass = 2
	MemHigh    MemoryClass = 3
	MemExtreme MemoryClass = 4
)

type StorageClass int

const (
	StorageUnknown StorageClass = 0
	StorageLow     StorageClass = 1
	StorageMedium  StorageClass = 2
	StorageHigh    StorageClass = 3
	StorageExtreme StorageClass = 4
)

type NetworkClass int

const (
	NetworkUnknown NetworkClass = 0
	NetworkLow     NetworkClass = 1
	NetworkMedium  NetworkClass = 2
	NetworkHigh    NetworkClass = 3
	NetworkExtreme NetworkClass = 4
)

type ThermalClass int

const (
	ThermalUnknown ThermalClass = 0
	ThermalLow     ThermalClass = 1
	ThermalMedium  ThermalClass = 2
	ThermalHigh    ThermalClass = 3
	ThermalExtreme ThermalClass = 4
)

// ── Device Profile ──
// Per roadmap §9: Device ID, OS, Arch, CPU/Memory/Storage/Network/Thermal Class,
// Preferred Chunk/Streams/Compression/Budget.

// DeviceProfile stores learned device capabilities and preferences.
// Updated after every successful transfer. Expires after TTL.
type DeviceProfile struct {
	DeviceID  string         `json:"device_id"`
	OS        string         `json:"os"`
	Arch      string         `json:"arch"`

	// Capability classes.
	CPUClass     CPUClass     `json:"cpu_class"`
	MemoryClass  MemoryClass  `json:"memory_class"`
	StorageClass StorageClass `json:"storage_class"`
	NetworkClass NetworkClass `json:"network_class"`
	ThermalClass ThermalClass `json:"thermal_class"`

	// Learned preferences (from past successful transfers).
	PreferredChunkSize    int     `json:"preferred_chunk_size"`
	PreferredStreams      int     `json:"preferred_streams"`
	PreferredCompression  int     `json:"preferred_compression"` // level 0-9
	PreferredBudget       float64 `json:"preferred_budget"`      // 0.0-1.0

	// Historical stats.
	AvgCPU        float64   `json:"avg_cpu"`
	AvgThermal    float64   `json:"avg_thermal"`
	BestPMTU      int       `json:"best_pmtu"`
	BestBDP       int64     `json:"best_bdp"`
	AvgRTT        float64   `json:"avg_rtt"`
	BestUtility   float64   `json:"best_utility"`

	// Metadata.
	Confidence  float64   `json:"confidence"`   // 0.0-1.0
	TransferCount int     `json:"transfer_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// NewDeviceProfile creates a new device profile with default values.
func NewDeviceProfile(deviceID, osName, arch string) *DeviceProfile {
	now := time.Now()
	return &DeviceProfile{
		DeviceID:          deviceID,
		OS:                osName,
		Arch:              arch,
		Confidence:        0.5, // start neutral
		PreferredBudget:   0.8,
		PreferredChunkSize: 65536,   // 64KB default
		PreferredStreams:   2,       // 2 streams default
		PreferredCompression: 3,     // moderate compression
		CreatedAt:         now,
		UpdatedAt:         now,
		ExpiresAt:         now.Add(DefaultProfileTTL),
	}
}

// Expired returns true if the profile has exceeded its TTL.
func (p *DeviceProfile) Expired() bool {
	return time.Now().After(p.ExpiresAt)
}

// UpdateFromTransfer applies learnings from a completed transfer.
// Per roadmap §18: Transfer Ends → Aggregator → Summary → Update Profile.
func (p *DeviceProfile) UpdateFromTransfer(avgCPU, avgThermal, avgRTT, utility float64,
	chunkSize, streams, compression int, pmtu int, bdp int64) {

	p.TransferCount++
	n := float64(p.TransferCount)

	// Exponential moving average for historical stats.
	p.AvgCPU = p.AvgCPU*(1-1/n) + avgCPU*(1/n)
	p.AvgThermal = p.AvgThermal*(1-1/n) + avgThermal*(1/n)
	p.AvgRTT = p.AvgRTT*(1-1/n) + avgRTT*(1/n)

	if utility > p.BestUtility {
		p.BestUtility = utility
	}
	if pmtu > p.BestPMTU {
		p.BestPMTU = pmtu
	}
	if bdp > p.BestBDP {
		p.BestBDP = bdp
	}

	// Update preferred parameters if this transfer was better than average.
	if utility > 0.6 {
		p.PreferredChunkSize = chunkSize
		p.PreferredStreams = streams
		p.PreferredCompression = compression
	}

	p.UpdatedAt = time.Now()
	p.ExtendTTL()
}

// ExtendTTL refreshes the profile's expiry time.
func (p *DeviceProfile) ExtendTTL() {
	p.ExpiresAt = time.Now().Add(DefaultProfileTTL)
}

// ── Profile Manager ──

// ProfileManager stores and manages device profiles.
type ProfileManager struct {
	mu       sync.Mutex
	profiles map[string]*DeviceProfile // deviceID → profile
	maxSize  int
}

// NewProfileManager creates a profile manager.
func NewProfileManager() *ProfileManager {
	return &ProfileManager{
		profiles: make(map[string]*DeviceProfile),
		maxSize:  MaxProfiles,
	}
}

// Get retrieves a profile by device ID. Returns nil if not found or expired.
func (pm *ProfileManager) Get(deviceID string) *DeviceProfile {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	p, ok := pm.profiles[deviceID]
	if !ok {
		return nil
	}
	if p.Expired() {
		delete(pm.profiles, deviceID)
		return nil
	}
	return p
}

// Set stores or updates a device profile.
func (pm *ProfileManager) Set(profile *DeviceProfile) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	// Evict oldest if at capacity.
	if len(pm.profiles) >= pm.maxSize {
		pm.evictOldest()
	}

	pm.profiles[profile.DeviceID] = profile
}

// Delete removes a profile.
func (pm *ProfileManager) Delete(deviceID string) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	delete(pm.profiles, deviceID)
}

// Cleanup removes expired profiles. Returns count removed.
// Per roadmap §24: Everything cleans itself. No maintenance required.
func (pm *ProfileManager) Cleanup() int {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	now := time.Now()
	count := 0
	for id, p := range pm.profiles {
		if now.After(p.ExpiresAt) {
			delete(pm.profiles, id)
			count++
		}
	}
	return count
}

// Count returns the number of stored profiles.
func (pm *ProfileManager) Count() int {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	return len(pm.profiles)
}

func (pm *ProfileManager) evictOldest() {
	var oldestID string
	var oldestTime time.Time
	for id, p := range pm.profiles {
		if oldestID == "" || p.UpdatedAt.Before(oldestTime) {
			oldestID = id
			oldestTime = p.UpdatedAt
		}
	}
	if oldestID != "" {
		delete(pm.profiles, oldestID)
	}
}

// ── Confidence Engine ──
// Per roadmap §11: Every parameter gets confidence.
// Per roadmap §12: Optimization worked → increase. Failed → decrease. Slowly.

// ConfidenceManager tracks confidence for tunable parameters.
type ConfidenceManager struct {
	mu         sync.Mutex
	values     map[string]float64 // param name → confidence 0.0-1.0
	changeRate float64
}

// NewConfidenceManager creates a confidence manager.
// Per roadmap §12: Confidence changes slowly.
func NewConfidenceManager() *ConfidenceManager {
	return &ConfidenceManager{
		values:     make(map[string]float64),
		changeRate: ConfidenceChangeRate,
	}
}

// Get returns the confidence for a parameter. Returns defaultConfidence if unknown.
func (cm *ConfidenceManager) Get(param string, defaultConfidence float64) float64 {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	v, ok := cm.values[param]
	if !ok {
		return defaultConfidence
	}
	return v
}

// ReportSuccess increases confidence for a parameter.
// Per roadmap §12: Optimization worked → Increase Confidence.
func (cm *ConfidenceManager) ReportSuccess(param string) {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	v := cm.values[param]
	v += cm.changeRate * (1 - v) // asymptotic approach to 1.0
	if v > 1.0 {
		v = 1.0
	}
	cm.values[param] = v
}

// ReportFailure decreases confidence for a parameter.
// Per roadmap §12: Optimization Failed → Decrease Confidence.
func (cm *ConfidenceManager) ReportFailure(param string) {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	v := cm.values[param]
	v -= cm.changeRate * v // asymptotic approach to 0.0
	if v < 0.01 {
		v = 0.01 // never go to zero — room for recovery
	}
	cm.values[param] = v
}

// High returns true if confidence is above the high threshold (0.7).
// Per roadmap §11: High Confidence → Large Step.
func (cm *ConfidenceManager) High(param string) bool {
	return cm.Get(param, 0.5) >= 0.7
}

// Low returns true if confidence is below the low threshold (0.3).
// Per roadmap §11: Low Confidence → Small Step.
func (cm *ConfidenceManager) Low(param string) bool {
	return cm.Get(param, 0.5) < 0.3
}

// Reset clears all confidence values (for testing).
func (cm *ConfidenceManager) Reset() {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	cm.values = make(map[string]float64)
}

// ── Trend Engine ──
// Per roadmap §17: Observe last few seconds → RTT/CPU/Thermal/Loss/Utility Trend.

// TrendDirection represents the direction of a trend.
type TrendDirection int

const (
	TrendStable  TrendDirection = 0
	TrendUp      TrendDirection = 1
	TrendDown    TrendDirection = 2
	TrendVolatile TrendDirection = 3
)

func (t TrendDirection) String() string {
	switch t {
	case TrendUp:
		return "up"
	case TrendDown:
		return "down"
	case TrendVolatile:
		return "volatile"
	default:
		return "stable"
	}
}

// TrendResult contains calculated trend information.
type TrendResult struct {
	Direction   TrendDirection `json:"direction"`
	Slope       float64        `json:"slope"`        // per-sample change rate
	AvgValue    float64        `json:"avg_value"`
	StdDev      float64        `json:"std_dev"`
	Samples     int            `json:"samples"`
}

// TrendEngine calculates trends over a sliding window of samples.
// Per roadmap §17: Trend helps predict future conditions.
type TrendEngine struct {
	mu      sync.Mutex
	samples []float64
	maxSize int
}

// NewTrendEngine creates a trend engine.
func NewTrendEngine() *TrendEngine {
	return &TrendEngine{
		maxSize: TrendWindowSamples,
	}
}

// Add appends a sample. Oldest auto-drops when buffer is full.
func (te *TrendEngine) Add(value float64) {
	te.mu.Lock()
	defer te.mu.Unlock()

	te.samples = append(te.samples, value)
	if len(te.samples) > te.maxSize {
		te.samples = te.samples[len(te.samples)-te.maxSize:]
	}
}

// Analyze calculates the current trend.
func (te *TrendEngine) Analyze() TrendResult {
	te.mu.Lock()
	defer te.mu.Unlock()

	if len(te.samples) == 0 {
		return TrendResult{Direction: TrendStable, Samples: 0}
	}

	n := len(te.samples)

	// Calculate average.
	var sum float64
	for _, v := range te.samples {
		sum += v
	}
	avg := sum / float64(n)

	// Calculate standard deviation.
	var varianceSum float64
	for _, v := range te.samples {
		diff := v - avg
		varianceSum += diff * diff
	}
	stdDev := math.Sqrt(varianceSum / float64(n))

	// Calculate slope via simple linear regression.
	var slope float64
	if n >= 2 {
		var xMean, yMean float64
		for i, v := range te.samples {
			xMean += float64(i)
			yMean += v
		}
		xMean /= float64(n)
		yMean /= float64(n)

		var num, den float64
		for i, v := range te.samples {
			x := float64(i) - xMean
			y := v - yMean
			num += x * y
			den += x * x
		}
		if den != 0 {
			slope = num / den
		}
	}

	// Determine direction based on slope and volatility.
	dir := TrendStable
	if stdDev > 0.5*avg && avg > 0.01 {
		dir = TrendVolatile
	} else if slope > 0.05*avg {
		dir = TrendUp
	} else if slope < -0.05*avg {
		dir = TrendDown
	}

	return TrendResult{
		Direction: dir,
		Slope:     slope,
		AvgValue:  avg,
		StdDev:    stdDev,
		Samples:   n,
	}
}

// Reset clears all samples.
func (te *TrendEngine) Reset() {
	te.mu.Lock()
	defer te.mu.Unlock()
	te.samples = nil
}

// ── Warm Start ──
// Per roadmap §10: Transfer Starts → Lookup Profile → Restore Parameters.

// WarmStartManager restores learned parameters on session start.
type WarmStartManager struct {
	profiles *ProfileManager
}

// NewWarmStartManager creates a warm start manager.
func NewWarmStartManager(profiles *ProfileManager) *WarmStartManager {
	return &WarmStartManager{
		profiles: profiles,
	}
}

// WarmStartResult contains suggested parameters for a new transfer.
// Per roadmap §10: Warm Start is always a suggestion, never an assumption.
type WarmStartResult struct {
	ProfileFound  bool    `json:"profile_found"`
	Confidence    float64 `json:"confidence"`
	ChunkSize     int     `json:"chunk_size"`
	Streams       int     `json:"streams"`
	Compression   int     `json:"compression"`
	Budget        float64 `json:"budget"`
	PMTU          int     `json:"pmtu"`
	BDP           int64   `json:"bdp"`
}

// Lookup finds a device profile and returns suggested start parameters.
// Returns zero-valued result if no profile found.
func (wm *WarmStartManager) Lookup(deviceID string) WarmStartResult {
	p := wm.profiles.Get(deviceID)
	if p == nil {
		return WarmStartResult{ProfileFound: false}
	}

	return WarmStartResult{
		ProfileFound: true,
		Confidence:   p.Confidence,
		ChunkSize:    p.PreferredChunkSize,
		Streams:      p.PreferredStreams,
		Compression:  p.PreferredCompression,
		Budget:       p.PreferredBudget,
		PMTU:         p.BestPMTU,
		BDP:          p.BestBDP,
	}
}

// ── Capability Cache ──
// Per roadmap §21: Remember supports ECN, Migration, Compression, GSO, Resume.
// Next session → Skip re-detection if confidence is high.

// CapabilityCache remembers detected platform capabilities.
type CapabilityCache struct {
	mu         sync.Mutex
	caps       map[string]bool   // capability name → supported
	confidence map[string]float64 // capability name → confidence
}

// NewCapabilityCache creates a capability cache.
func NewCapabilityCache() *CapabilityCache {
	return &CapabilityCache{
		caps:       make(map[string]bool),
		confidence: make(map[string]float64),
	}
}

// Set records a capability detection result.
func (cc *CapabilityCache) Set(name string, supported bool) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	cc.caps[name] = supported
	cc.confidence[name] = 0.9 // high confidence after direct detection
}

// Get retrieves a cached capability. Returns (supported, found, confidence).
func (cc *CapabilityCache) Get(name string) (supported, found bool, confidence float64) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	s, ok := cc.caps[name]
	if !ok {
		return false, false, 0
	}
	return s, true, cc.confidence[name]
}

// ShouldRedetect returns true if confidence is low enough to warrant re-detection.
func (cc *CapabilityCache) ShouldRedetect(name string) bool {
	_, found, conf := cc.Get(name)
	return !found || conf < 0.5
}

// Invalidate reduces confidence for a capability (called after a failed attempt).
func (cc *CapabilityCache) Invalidate(name string) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if _, ok := cc.confidence[name]; ok {
		cc.confidence[name] *= 0.5
		if cc.confidence[name] < 0.1 {
			delete(cc.caps, name)
			delete(cc.confidence, name)
		}
	}
}

// ── Failure Database ──
// Per roadmap §22: Remember only important failures.

// FailureRecord stores one important failure.
type FailureRecord struct {
	Type      string    `json:"type"`      // "compression", "migration", "pmtu", "handshake"
	Detail    string    `json:"detail"`
	Count     int       `json:"count"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// FailureDatabase remembers important failures to avoid known bad paths.
// Per roadmap §22: Next Session → Avoid Known Bad Path.
type FailureDatabase struct {
	mu      sync.Mutex
	failures map[string]*FailureRecord
	maxSize int
}

// NewFailureDatabase creates a failure database.
func NewFailureDatabase() *FailureDatabase {
	return &FailureDatabase{
		failures: make(map[string]*FailureRecord),
		maxSize:  MaxFailureRecords,
	}
}

// Record adds or increments a failure.
func (fd *FailureDatabase) Record(failureType, detail string) {
	fd.mu.Lock()
	defer fd.mu.Unlock()

	key := failureType + ":" + detail
	now := time.Now()

	if rec, ok := fd.failures[key]; ok {
		rec.Count++
		rec.LastSeen = now
	} else {
		// Evict oldest if at capacity.
		if len(fd.failures) >= fd.maxSize {
			fd.evictOldest()
		}
		fd.failures[key] = &FailureRecord{
			Type:      failureType,
			Detail:    detail,
			Count:     1,
			FirstSeen: now,
			LastSeen:  now,
		}
	}
}

// HasFailure returns true if a failure type has been recorded recently.
func (fd *FailureDatabase) HasFailure(failureType string, within time.Duration) bool {
	fd.mu.Lock()
	defer fd.mu.Unlock()

	cutoff := time.Now().Add(-within)
	for _, rec := range fd.failures {
		if rec.Type == failureType && rec.LastSeen.After(cutoff) {
			return true
		}
	}
	return false
}

// FailureCount returns how many times a specific failure has occurred.
func (fd *FailureDatabase) FailureCount(failureType, detail string) int {
	fd.mu.Lock()
	defer fd.mu.Unlock()

	key := failureType + ":" + detail
	if rec, ok := fd.failures[key]; ok {
		return rec.Count
	}
	return 0
}

// Cleanup removes failures older than maxAge. Returns count removed.
func (fd *FailureDatabase) Cleanup(maxAge time.Duration) int {
	fd.mu.Lock()
	defer fd.mu.Unlock()

	cutoff := time.Now().Add(-maxAge)
	count := 0
	for k, rec := range fd.failures {
        // If maxAge is effectively zero or negative, treat all as expired.
        if maxAge <= 0 || rec.LastSeen.Before(cutoff) {
			delete(fd.failures, k)
			count++
		}
	}
	return count
}

func (fd *FailureDatabase) evictOldest() {
	var oldestKey string
	var oldestTime time.Time
	for k, rec := range fd.failures {
		if oldestKey == "" || rec.LastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = rec.LastSeen
		}
	}
	if oldestKey != "" {
		delete(fd.failures, oldestKey)
	}
}

// ── Rollback Memory ──
// Per roadmap §20: Every Successful Optimization → Save Last Stable State.
// If Future Optimization Fails → Rollback Immediately.

// StableState captures a checkpoint of working parameters.
type StableState struct {
	ChunkSize   int       `json:"chunk_size"`
	Streams     int       `json:"streams"`
	Compression int       `json:"compression"`
	Budget      float64   `json:"budget"`
	Timestamp   time.Time `json:"timestamp"`
}

// RollbackMemory saves the last known good state for immediate rollback.
type RollbackMemory struct {
	mu    sync.Mutex
	state *StableState
}

// NewRollbackMemory creates rollback memory.
func NewRollbackMemory() *RollbackMemory {
	return &RollbackMemory{}
}

// Save stores the current stable state.
// Per roadmap §20: Every Successful Optimization → Save.
func (rm *RollbackMemory) Save(chunkSize, streams, compression int, budget float64) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.state = &StableState{
		ChunkSize:   chunkSize,
		Streams:     streams,
		Compression: compression,
		Budget:      budget,
		Timestamp:   time.Now(),
	}
}

// Rollback returns the last stable state. Returns nil if no state saved.
// Per roadmap §20: If Future Optimization Fails → Rollback Immediately.
func (rm *RollbackMemory) Rollback() *StableState {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if rm.state == nil {
		return nil
	}
	return &StableState{
		ChunkSize:   rm.state.ChunkSize,
		Streams:     rm.state.Streams,
		Compression: rm.state.Compression,
		Budget:      rm.state.Budget,
		Timestamp:   rm.state.Timestamp,
	}
}

// HasState returns true if a stable state has been saved.
func (rm *RollbackMemory) HasState() bool {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	return rm.state != nil
}

// Clear resets the rollback memory.
func (rm *RollbackMemory) Clear() {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.state = nil
}

// ── Knowledge Engine (Facade) ──
// Per roadmap §14: Merge Device Profiles, Confidence, Trend, Warm Start,
// Capability Cache, Failure Database, Rollback Memory.

// KnowledgeEngine combines all knowledge subsystems into one facade.
// Every transfer improves future transfers. No runtime AI. Pure statistics.
type KnowledgeEngine struct {
	Profiles       *ProfileManager
	Confidence     *ConfidenceManager
	Trend          *TrendEngine
	WarmStart      *WarmStartManager
	CapabilityCache *CapabilityCache
	FailureDB      *FailureDatabase
	RollbackMem    *RollbackMemory
}

// NewKnowledgeEngine creates a fully-wired knowledge engine.
func NewKnowledgeEngine() *KnowledgeEngine {
	pm := NewProfileManager()
	return &KnowledgeEngine{
		Profiles:       pm,
		Confidence:     NewConfidenceManager(),
		Trend:          NewTrendEngine(),
		WarmStart:      NewWarmStartManager(pm),
		CapabilityCache: NewCapabilityCache(),
		FailureDB:      NewFailureDatabase(),
		RollbackMem:    NewRollbackMemory(),
	}
}

// Cleanup performs housekeeping across all subsystems.
func (ke *KnowledgeEngine) Cleanup() (profilesRemoved, failuresRemoved int) {
	profilesRemoved = ke.Profiles.Cleanup()
	failuresRemoved = ke.FailureDB.Cleanup(DefaultProfileTTL)
	return
}

// ── Helpers ──

// min returns the smaller of two ints.
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// maxInt returns the larger of two ints.
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// Ensure sort is used.
var _ = sort.Ints
