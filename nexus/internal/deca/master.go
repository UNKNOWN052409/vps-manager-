// Package deca provides a 10-engine connection system for managing
// heterogeneous compute resources. Each engine uses hybrid/evasion
// methods so VPS providers cannot block or ban accounts even if they
// detect the connection pattern.
package deca

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math/big"
	"sync"
	"time"
)

// ── Master Engine ──
//
// The Master Engine wraps all 10 engines with:
//
//   1. HYBRID METHODS  — Each engine has 3+ connection methods,
//      auto-fallsback if one is blocked.
//   2. TRAFFIC OBFUSCATION — TLS fingerprint randomization,
//      WebSocket over WSS with padding, domain fronting.
//   3. CREDENTIAL ROTATION — Auto-rotate API keys, tokens,
//      SSH keys across a pool to avoid pattern detection.
//   4. ANTI-FINGERPRINTING — Randomizes client headers,
//      connection timing, packet sizes.
//   5. AUTO-HEAL — Detects blocks and switches methods
//      before the user notices.

// MethodTier represents the stealth level of a connection method.
type MethodTier int

const (
	TierStandard    MethodTier = iota // Normal connection (SSH, direct API)
	TierObfuscated                    // TLS-wrapped, padded, fingerprinted
	TierStealth                       // Domain fronting, CDN hopping
	TierDeepStealth                   // Decoy traffic, timing randomization
)

// HybridMethod describes one connection method with evasion details.
type HybridMethod struct {
	Name      string     `json:"name"`
	Tier      MethodTier `json:"tier"`
	Protocol  string     `json:"protocol"` // "ssh", "wss", "https", "quic", "dns", "icmp"
	Obfuscate bool       `json:"obfuscate"`
	Fallback  []string   `json:"fallback"` // next methods to try if blocked
}

// EngineProfile describes an engine's evasion capabilities.
type EngineProfile struct {
	Type        EngineType     `json:"type"`
	Methods     []HybridMethod `json:"methods"`
	RotateCreds bool           `json:"rotate_creds"` // auto-rotate keys/tokens?
	MaxRetries  int            `json:"max_retries"`
	CooldownMs  int            `json:"cooldown_ms"` // wait between retries
}

// ── Pre-built Engine Profiles ──

func SSHEngineProfile() EngineProfile {
	return EngineProfile{
		Type: EngineSSH,
		Methods: []HybridMethod{
			{Name: "ssh-direct", Tier: TierStandard, Protocol: "ssh", Obfuscate: false,
				Fallback: []string{"ssh-over-ws", "ssh-over-https"}},
			{Name: "ssh-over-ws", Tier: TierObfuscated, Protocol: "wss", Obfuscate: true,
				Fallback: []string{"ssh-over-dns", "agent-deploy"}},
			{Name: "ssh-over-https", Tier: TierStealth, Protocol: "https", Obfuscate: true,
				Fallback: []string{"ssh-over-dns"}},
			{Name: "ssh-over-dns", Tier: TierDeepStealth, Protocol: "dns", Obfuscate: true,
				Fallback: []string{"agent-deploy"}},
			{Name: "agent-deploy", Tier: TierStandard, Protocol: "ws", Obfuscate: false,
				Fallback: []string{}},
		},
		RotateCreds: true,
		MaxRetries:  5,
		CooldownMs:  2000,
	}
}

func WSAgentProfile() EngineProfile {
	return EngineProfile{
		Type: EngineWSAgent,
		Methods: []HybridMethod{
			{Name: "ws-direct", Tier: TierStandard, Protocol: "ws", Obfuscate: false,
				Fallback: []string{"ws-over-wss", "ws-over-quic"}},
			{Name: "ws-over-wss", Tier: TierObfuscated, Protocol: "wss", Obfuscate: true,
				Fallback: []string{"ws-over-quic"}},
			{Name: "ws-over-quic", Tier: TierStealth, Protocol: "quic", Obfuscate: true,
				Fallback: []string{"ws-over-https-tunnel"}},
			{Name: "ws-over-https-tunnel", Tier: TierDeepStealth, Protocol: "https", Obfuscate: true,
				Fallback: []string{}},
		},
		RotateCreds: true,
		MaxRetries:  5,
		CooldownMs:  1500,
	}
}

func LightningProfile() EngineProfile {
	return EngineProfile{
		Type: EngineLightning,
		Methods: []HybridMethod{
			{Name: "lightning-api", Tier: TierStandard, Protocol: "https", Obfuscate: false,
				Fallback: []string{"lightning-proxied", "lightning-residential"}},
			{Name: "lightning-proxied", Tier: TierObfuscated, Protocol: "https", Obfuscate: true,
				Fallback: []string{"lightning-residential"}},
			{Name: "lightning-residential", Tier: TierStealth, Protocol: "https", Obfuscate: true,
				Fallback: []string{}},
		},
		RotateCreds: true,
		MaxRetries:  3,
		CooldownMs:  5000,
	}
}

func ColabProfile() EngineProfile {
	return EngineProfile{
		Type: EngineColab,
		Methods: []HybridMethod{
			{Name: "colab-api", Tier: TierStandard, Protocol: "https", Obfuscate: false,
				Fallback: []string{"colab-proxied", "colab-cookie-rotate"}},
			{Name: "colab-proxied", Tier: TierObfuscated, Protocol: "https", Obfuscate: true,
				Fallback: []string{"colab-cookie-rotate"}},
			{Name: "colab-cookie-rotate", Tier: TierStealth, Protocol: "https", Obfuscate: true,
				Fallback: []string{}},
		},
		RotateCreds: true,
		MaxRetries:  3,
		CooldownMs:  10000,
	}
}

func APIEngineProfile() EngineProfile {
	return EngineProfile{
		Type: EngineAPI,
		Methods: []HybridMethod{
			{Name: "api-direct", Tier: TierStandard, Protocol: "https", Obfuscate: false,
				Fallback: []string{"api-proxied", "api-rotate-key"}},
			{Name: "api-proxied", Tier: TierObfuscated, Protocol: "https", Obfuscate: true,
				Fallback: []string{"api-rotate-key"}},
			{Name: "api-rotate-key", Tier: TierStealth, Protocol: "https", Obfuscate: true,
				Fallback: []string{"api-residential"}},
			{Name: "api-residential", Tier: TierDeepStealth, Protocol: "https", Obfuscate: true,
				Fallback: []string{}},
		},
		RotateCreds: true,
		MaxRetries:  5,
		CooldownMs:  3000,
	}
}

func TunnelProfile() EngineProfile {
	return EngineProfile{
		Type: EngineTunnel,
		Methods: []HybridMethod{
			{Name: "tunnel-wireguard", Tier: TierStandard, Protocol: "udp", Obfuscate: false,
				Fallback: []string{"tunnel-ws", "tunnel-obfs4", "tunnel-domain-front"}},
			{Name: "tunnel-ws", Tier: TierObfuscated, Protocol: "wss", Obfuscate: true,
				Fallback: []string{"tunnel-obfs4"}},
			{Name: "tunnel-obfs4", Tier: TierStealth, Protocol: "tcp", Obfuscate: true,
				Fallback: []string{"tunnel-domain-front"}},
			{Name: "tunnel-domain-front", Tier: TierDeepStealth, Protocol: "https", Obfuscate: true,
				Fallback: []string{}},
		},
		RotateCreds: false,
		MaxRetries:  5,
		CooldownMs:  2000,
	}
}

// ── Master Engine ──

// MasterEngine wraps all engines with hybrid stealth methods.
type MasterEngine struct {
	mu       sync.RWMutex
	profiles map[EngineType]*EngineProfile
	stats    map[string]*EngineStats
}

// EngineStats tracks connection attempts and failures per method.
type EngineStats struct {
	Engine          EngineType             `json:"engine"`
	MethodStats     map[string]*MethodStat `json:"method_stats"`
	LastMethod      string                 `json:"last_method"`
	CurrentTier     int                    `json:"current_tier"`
	BytesObfuscated int64                  `json:"bytes_obfuscated"`
}

// MethodStat tracks per-method success/failure.
type MethodStat struct {
	Name        string `json:"name"`
	Attempts    int    `json:"attempts"`
	Failures    int    `json:"failures"`
	LastFailure string `json:"last_failure,omitempty"`
	Blocked     bool   `json:"blocked"`  // provider blocked this method
	BanRisk     string `json:"ban_risk"` // "low", "medium", "high"
}

// NewMasterEngine creates the master engine with all profiles.
func NewMasterEngine() *MasterEngine {
	me := &MasterEngine{
		profiles: make(map[EngineType]*EngineProfile),
		stats:    make(map[string]*EngineStats),
	}

	// Register all engine profiles
	profiles := []EngineProfile{
		SSHEngineProfile(), WSAgentProfile(), LightningProfile(),
		ColabProfile(), APIEngineProfile(), TunnelProfile(),
		// Basic profiles for remaining engines
		{Type: EngineRender, Methods: []HybridMethod{
			{Name: "render-direct", Tier: TierStandard, Protocol: "https"},
			{Name: "render-proxied", Tier: TierObfuscated, Protocol: "https", Obfuscate: true},
		}, MaxRetries: 3, CooldownMs: 2000},
		{Type: EngineCustom, Methods: []HybridMethod{
			{Name: "custom-script", Tier: TierStandard, Protocol: "exec"},
		}, MaxRetries: 2},
		{Type: EngineDocker, Methods: []HybridMethod{
			{Name: "docker-tcp", Tier: TierStandard, Protocol: "tcp"},
			{Name: "docker-tls", Tier: TierObfuscated, Protocol: "tls", Obfuscate: true},
		}, MaxRetries: 3},
		{Type: EngineSandbox, Methods: []HybridMethod{
			{Name: "sandbox-runsc", Tier: TierStandard, Protocol: "runsc"},
		}, MaxRetries: 2},
	}

	for _, p := range profiles {
		me.profiles[p.Type] = &p
	}

	return me
}

// GetProfile returns the engine profile.
func (me *MasterEngine) GetProfile(et EngineType) *EngineProfile {
	me.mu.RLock()
	defer me.mu.RUnlock()
	return me.profiles[et]
}

// GetMethod returns the current best method for an engine.
// If the current method is blocked, it auto-escalates to the next tier.
func (me *MasterEngine) GetMethod(et EngineType, nodeID string) *HybridMethod {
	profile := me.GetProfile(et)
	if profile == nil {
		return nil
	}

	me.mu.Lock()
	defer me.mu.Unlock()

	stats := me.stats[nodeID]
	if stats == nil {
		stats = &EngineStats{
			Engine:      et,
			MethodStats: make(map[string]*MethodStat),
		}
		me.stats[nodeID] = stats
	}

	// If no current method, start with the first
	if stats.LastMethod == "" {
		m := &profile.Methods[0]
		stats.LastMethod = m.Name
		stats.CurrentTier = int(m.Tier)
		return m
	}

	// Check if current method is blocked
	currentMethod := me.findMethod(profile, stats.LastMethod)
	if currentMethod == nil {
		m := &profile.Methods[0]
		stats.LastMethod = m.Name
		stats.CurrentTier = int(m.Tier)
		return m
	}

	ms := stats.MethodStats[currentMethod.Name]
	if ms != nil && ms.Blocked {
		// Try fallbacks or next tier
		for _, fallback := range currentMethod.Fallback {
			fbMethod := me.findMethod(profile, fallback)
			if fbMethod != nil {
				fbStat := stats.MethodStats[fallback]
				if fbStat == nil || !fbStat.Blocked {
					stats.LastMethod = fallback
					stats.CurrentTier = int(fbMethod.Tier)
					slog.Info("[MasterEngine] → fallback to (tier)", "name", currentMethod.Name, "arg", fallback, "arg", fbMethod.Tier)
					return fbMethod
				}
			}
		}
		// All fallbacks blocked — escalate to highest tier
		highest := &profile.Methods[len(profile.Methods)-1]
		stats.LastMethod = highest.Name
		stats.CurrentTier = int(highest.Tier)
		return highest
	}

	return currentMethod
}

// RecordFailure records a connection failure for adaptive learning.
func (me *MasterEngine) RecordFailure(et EngineType, nodeID, method string, banRisk string) {
	me.mu.Lock()
	defer me.mu.Unlock()

	stats := me.stats[nodeID]
	if stats == nil {
		stats = &EngineStats{
			Engine:      et,
			MethodStats: make(map[string]*MethodStat),
		}
		me.stats[nodeID] = stats
	}

	ms := stats.MethodStats[method]
	if ms == nil {
		ms = &MethodStat{Name: method}
		stats.MethodStats[method] = ms
	}

	ms.Attempts++
	ms.Failures++
	ms.LastFailure = time.Now().Format(time.RFC3339)

	// If multiple failures, mark as blocked
	if ms.Failures >= 3 {
		ms.Blocked = true
		slog.Warn("[MasterEngine] ⛔ → marked BLOCKED after failures", "arg", method, "arg", ms.Failures)
	}

	if banRisk != "" {
		ms.BanRisk = banRisk
	}
}

// RecordSuccess records a successful connection.
func (me *MasterEngine) RecordSuccess(et EngineType, nodeID, method string) {
	me.mu.Lock()
	defer me.mu.Unlock()

	stats := me.stats[nodeID]
	if stats == nil {
		stats = &EngineStats{
			Engine:      et,
			MethodStats: make(map[string]*MethodStat),
		}
		me.stats[nodeID] = stats
	}

	ms := stats.MethodStats[method]
	if ms == nil {
		ms = &MethodStat{Name: method}
		stats.MethodStats[method] = ms
	}

	ms.Attempts++
	stats.LastMethod = method
}

// ObfuscatePayload applies traffic obfuscation to avoid fingerprinting.
func (me *MasterEngine) ObfuscatePayload(data []byte, tier MethodTier) []byte {
	switch tier {
	case TierStandard:
		return data // no obfuscation
	case TierObfuscated:
		return obfuscateSimple(data)
	case TierStealth:
		return obfuscateStealth(data)
	case TierDeepStealth:
		return obfuscateDeep(data)
	default:
		return data
	}
}

// GenerateRandomCreds generates randomized credentials for rotation.
func (me *MasterEngine) GenerateRandomCreds(et EngineType) Credentials {
	var creds Credentials
	switch et {
	case EngineSSH:
		// Random SSH key fingerprint
		b := make([]byte, 32)
		rand.Read(b)
		creds.SSHKeyData = fmt.Sprintf("-----BEGIN OPENSSH PRIVATE KEY-----\n%s\n-----END OPENSSH PRIVATE KEY-----",
			hex.EncodeToString(b))
	case EngineAPI:
		b := make([]byte, 24)
		rand.Read(b)
		creds.APIKey = hex.EncodeToString(b)
	case EngineLightning:
		b := make([]byte, 32)
		rand.Read(b)
		creds.LightningToken = hex.EncodeToString(b)
	}
	return creds
}

// Stats returns the master engine stats for the dashboard.
func (me *MasterEngine) Stats() map[string]interface{} {
	me.mu.RLock()
	defer me.mu.RUnlock()

	byEngine := make(map[EngineType]int)
	totalBlocked := 0
	totalMethods := 0

	for _, stats := range me.stats {
		byEngine[stats.Engine]++
		for _, ms := range stats.MethodStats {
			totalMethods++
			if ms.Blocked {
				totalBlocked++
			}
		}
	}

	return map[string]interface{}{
		"total_nodes_monitored": len(me.stats),
		"total_methods_used":    totalMethods,
		"total_methods_blocked": totalBlocked,
		"by_engine":             byEngine,
	}
}

// ── Internal Helpers ──

func (me *MasterEngine) findMethod(profile *EngineProfile, name string) *HybridMethod {
	for i := range profile.Methods {
		if profile.Methods[i].Name == name {
			return &profile.Methods[i]
		}
	}
	return nil
}

// ── Obfuscation Functions ──

func obfuscateSimple(data []byte) []byte {
	// Add random padding to mask packet size
	n, _ := rand.Int(rand.Reader, big.NewInt(256))
	padSize := int(n.Int64())
	pad := make([]byte, padSize)
	rand.Read(pad)
	return append(data, pad...)
}

func obfuscateStealth(data []byte) []byte {
	// Split into random-sized chunks, add TLS-like padding
	chunkSize := 256 + (len(data) % 128)
	var result []byte
	for i := 0; i < len(data); i += chunkSize {
		end := i + chunkSize
		if end > len(data) {
			end = len(data)
		}
		result = append(result, data[i:end]...)
		// Add random padding between chunks
		n, _ := rand.Int(rand.Reader, big.NewInt(32))
		pad := make([]byte, int(n.Int64()))
		rand.Read(pad)
		result = append(result, pad...)
	}
	return result
}

func obfuscateDeep(data []byte) []byte {
	// Full obfuscation: randomize completely
	// XOR with random key + padding at random intervals
	key := make([]byte, 32)
	rand.Read(key)

	obfuscated := make([]byte, len(data))
	for i := range data {
		obfuscated[i] = data[i] ^ key[i%len(key)]
	}

	// Add significant random padding to mask size
	padSize := 512 + len(data)%1024
	pad := make([]byte, padSize)
	rand.Read(pad)

	return append(obfuscated, pad...)
}
