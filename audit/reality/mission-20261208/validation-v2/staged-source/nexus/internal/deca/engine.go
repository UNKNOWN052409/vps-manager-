// Package deca provides a 10-engine connection system for managing
// heterogeneous compute resources — SSH VPS, WebSocket agents, cloud
// GPUs (Lightning AI, Colab), render farms, Docker, sandboxed
// containers, and proxy tunnels.
//
// Each engine implements the Engine interface. The SlotManager governs
// concurrent connection limits per provider type. The Pool aggregates
// bandwidth from all connected nodes for personal-device sharing.
package deca

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ── Types ──

// EngineType identifies one of the 10 connection engines.
type EngineType string

const (
	EngineSSH       EngineType = "ssh"        // #1  SSH key/password
	EngineWSAgent   EngineType = "wsagent"    // #2  WebSocket sentry agent
	EngineLightning EngineType = "lightning"  // #3  Lightning AI account
	EngineColab     EngineType = "colab"      // #4  Google Colab
	EngineRender    EngineType = "render"     // #5  Render farm (Blender etc.)
	EngineCustom    EngineType = "custom"     // #6  User-provided script
	EngineAPI       EngineType = "api"        // #7  Generic GPU cloud API
	EngineDocker    EngineType = "docker"     // #8  Remote Docker daemon
	EngineSandbox   EngineType = "sandbox"    // #9  gVisor sandbox
	EngineTunnel    EngineType = "tunnel"     // #10 Proxy/tunnel (WireGuard, FRP, ngrok)
	EngineVPSBridge EngineType = "vps_bridge" // #11 VPS Bridge via APK/tunnel connector
)

var AllEngines = []EngineType{
	EngineSSH, EngineWSAgent, EngineLightning, EngineColab,
	EngineRender, EngineCustom, EngineAPI, EngineDocker,
	EngineSandbox, EngineTunnel, EngineVPSBridge,
}

// EngineStatus represents the health of an engine connection.
type EngineStatus string

const (
	StatusUnknown      EngineStatus = "unknown"
	StatusDisconnected EngineStatus = "disconnected"
	StatusConnecting   EngineStatus = "connecting"
	StatusConnected    EngineStatus = "connected"
	StatusError        EngineStatus = "error"
	StatusClosed       EngineStatus = "closed"
)

// CapabilityUnavailableError means that the adapter cannot establish an
// observed provider effect. It must not be presented as a connected resource.
type CapabilityUnavailableError struct {
	Engine    EngineType   `json:"engine"`
	Operation string       `json:"operation"`
	Status    EngineStatus `json:"status"`
	Reason    string       `json:"reason"`
}

func (e *CapabilityUnavailableError) Error() string {
	return fmt.Sprintf("%s %s unavailable (%s): %s", e.Engine, e.Operation, e.Status, e.Reason)
}

// NodeEnumeration preserves partial data and makes failed coverage explicit.
// ObservedEngines counts successful ListNodes calls, not live connections.
type NodeEnumeration struct {
	Nodes               []*NodeInfo              `json:"nodes"`
	Errors              []EngineEnumerationError `json:"engine_errors"`
	RegisteredEngines   int                      `json:"registered_engines"`
	ObservedEngines     int                      `json:"observed_engines"`
	UnregisteredEngines []EngineType             `json:"unregistered_engines"`
}

type EngineEnumerationError struct {
	Engine EngineType `json:"engine"`
	Error  string     `json:"error"`
}

// EnumerationError distinguishes an incomplete search from an empty result.
type EnumerationError struct {
	Failures []EngineEnumerationError
}

func (e *EnumerationError) Error() string {
	parts := make([]string, 0, len(e.Failures))
	for _, failure := range e.Failures {
		parts = append(parts, fmt.Sprintf("%s: %s", failure.Engine, failure.Error))
	}
	return "incomplete node enumeration: " + strings.Join(parts, "; ")
}

// NodeInfo describes a connected compute resource.
type NodeInfo struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Engine         EngineType        `json:"engine"`
	Status         EngineStatus      `json:"status"`
	Provider       string            `json:"provider"` // e.g. "lightning.ai", "vast.ai", "zo.computer"
	Region         string            `json:"region,omitempty"`
	CPUCores       int               `json:"cpu_cores"`
	RAMGB          float64           `json:"ram_gb"`
	DiskGB         uint64            `json:"disk_gb"`
	GPUs           int               `json:"gpus"`
	GPUModel       string            `json:"gpu_model,omitempty"`
	VRAMGB         float64           `json:"vram_gb,omitempty"`
	BWGB           uint64            `json:"bw_gb,omitempty"`
	IP             string            `json:"ip,omitempty"`
	Country        string            `json:"country,omitempty"`
	PricePerHour   float64           `json:"price_per_hour,omitempty"`
	ConnectedSince time.Time         `json:"connected_since"`
	LastHeartbeat  time.Time         `json:"last_heartbeat"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	SSHAvailable   bool              `json:"ssh_available"`
}

// Credentials holds auth data for connecting to a resource.
type Credentials struct {
	// SSH
	SSHHost     string `json:"ssh_host,omitempty"`
	SSHPort     int    `json:"ssh_port,omitempty"`
	SSHUser     string `json:"ssh_user,omitempty"`
	SSHKeyPath  string `json:"ssh_key_path,omitempty"`
	SSHKeyData  string `json:"ssh_key_data,omitempty"` // PEM-encoded key
	SSHPassword string `json:"ssh_password,omitempty"`

	// Agent
	AgentBinary string `json:"agent_binary,omitempty"` // path to sentry binary
	NexusAddr   string `json:"nexus_addr,omitempty"`
	AuthToken   string `json:"auth_token,omitempty"`

	// Lightning AI
	LightningToken   string `json:"lightning_token,omitempty"`
	LightningTeam    string `json:"lightning_team,omitempty"`
	LightningCluster string `json:"lightning_cluster,omitempty"`

	// Colab
	ColabCookie    string `json:"colab_cookie,omitempty"`
	ColabRuntimeID string `json:"colab_runtime_id,omitempty"`

	// Render
	RenderURL    string `json:"render_url,omitempty"`
	RenderAPIKey string `json:"render_api_key,omitempty"`

	// Custom Script
	CustomScript string            `json:"custom_script,omitempty"`
	CustomEnv    map[string]string `json:"custom_env,omitempty"`

	// Generic API
	APIEndpoint  string `json:"api_endpoint,omitempty"`
	APIKey       string `json:"api_key,omitempty"`
	ProviderName string `json:"provider_name,omitempty"` // "vast", "runpod", "tensordock", etc.

	// Docker
	DockerHost string `json:"docker_host,omitempty"` // tcp://host:2375
	DockerCert string `json:"docker_cert,omitempty"`

	// Sandbox
	SandboxImage string `json:"sandbox_image,omitempty"`

	// Tunnel
	TunnelType   string `json:"tunnel_type,omitempty"` // "wireguard", "frp", "ngrok"
	TunnelConfig string `json:"tunnel_config,omitempty"`
	TunnelURL    string `json:"tunnel_url,omitempty"` // VPS Bridge tunnel endpoint
}

// ExecResult holds the output of a command execution.
type ExecResult struct {
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ExitCode   int    `json:"exit_code"`
	DurationMs int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

// ── Engine Interface ──

// Engine is the unified interface for all 10 connection methods.
type Engine interface {
	// Type returns the engine identifier.
	Type() EngineType

	// Name returns a human-readable name.
	Name() string

	// Connect establishes a connection using the provided credentials.
	// Returns a NodeInfo describing the connected resource and any error.
	Connect(ctx context.Context, creds Credentials) (*NodeInfo, error)

	// Disconnect terminates the connection.
	Disconnect(ctx context.Context, nodeID string) error

	// Exec runs a command on the connected node.
	Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error)

	// Status returns the current connection health.
	Status(ctx context.Context, nodeID string) (EngineStatus, error)

	// ListNodes returns all nodes managed by this engine.
	ListNodes(ctx context.Context) ([]*NodeInfo, error)

	// GetNode returns info for a specific node.
	GetNode(ctx context.Context, nodeID string) (*NodeInfo, error)

	// Capabilities describes what this engine supports.
	Capabilities() EngineCaps
}

// EngineCaps describes engine abilities.
type EngineCaps struct {
	SupportsExec       bool `json:"supports_exec"`
	SupportsTunnel     bool `json:"supports_tunnel"`
	SupportsFiles      bool `json:"supports_files"`
	SupportsGPU        bool `json:"supports_gpu"`
	SupportsPersistent bool `json:"supports_persistent"`
	MaxConcurrent      int  `json:"max_concurrent"` // 0 = unlimited
	NeedsBinaryDeploy  bool `json:"needs_binary_deploy"`
}

// ── Executor ──

// Executor manages all 10 engines and provides a unified API.
type Executor struct {
	mu          sync.RWMutex
	engines     map[EngineType]Engine
	slotManager *SlotManager
	pool        *BandwidthPool
}

// NewExecutor creates a new Deca engine executor.
func NewExecutor(slotMgr *SlotManager, pool *BandwidthPool) *Executor {
	return &Executor{
		engines:     make(map[EngineType]Engine),
		slotManager: slotMgr,
		pool:        pool,
	}
}

// RegisterEngine adds an engine to the executor.
func (e *Executor) RegisterEngine(eng Engine) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.engines[eng.Type()] = eng
}

// GetEngine returns an engine by type.
func (e *Executor) GetEngine(et EngineType) (Engine, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	eng, ok := e.engines[et]
	if !ok {
		return nil, fmt.Errorf("engine %s not registered", et)
	}
	return eng, nil
}

// Connect delegates to the appropriate engine and registers the node.
func (e *Executor) Connect(ctx context.Context, et EngineType, creds Credentials) (*NodeInfo, error) {
	eng, err := e.GetEngine(et)
	if err != nil {
		return nil, err
	}

	// Check slot availability
	if err := e.slotManager.Acquire(et, creds.ProviderName); err != nil {
		return nil, fmt.Errorf("slot: %w", err)
	}

	node, err := eng.Connect(ctx, creds)
	if err != nil {
		e.slotManager.Release(et, creds.ProviderName)
		return nil, err
	}
	if node == nil || node.ID == "" || node.Engine != et || node.Status != StatusConnected {
		e.slotManager.Release(et, creds.ProviderName)
		return nil, &CapabilityUnavailableError{
			Engine: et, Operation: "connect", Status: StatusUnknown,
			Reason: "engine did not return an identified connected node",
		}
	}

	return node, nil
}

// Disconnect delegates to the engine and releases the slot.
func (e *Executor) Disconnect(ctx context.Context, et EngineType, provider string, nodeID string) error {
	eng, err := e.GetEngine(et)
	if err != nil {
		return err
	}
	if err := eng.Disconnect(ctx, nodeID); err != nil {
		return err
	}
	e.slotManager.Release(et, provider)
	return nil
}

// Exec executes a command on a node through the appropriate engine.
func (e *Executor) Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error) {
	report := e.EnumerateNodes(ctx)
	for _, n := range report.Nodes {
		if n.ID == nodeID {
			if n.Status != StatusConnected {
				return nil, fmt.Errorf("node %s is not observed connected", nodeID)
			}
			for _, failure := range report.Errors {
				if failure.Engine == n.Engine {
					return nil, &EnumerationError{Failures: report.Errors}
				}
			}
			eng, err := e.GetEngine(n.Engine)
			if err != nil {
				return nil, err
			}
			return eng.Exec(ctx, nodeID, command, timeout)
		}
	}
	if len(report.Errors) != 0 {
		return nil, &EnumerationError{Failures: report.Errors}
	}
	return nil, fmt.Errorf("node %s not found in any engine", nodeID)
}

// EnumerateNodes snapshots registered adapters before making provider calls.
// A returned node plus an error is retained as partial data, never full coverage.
func (e *Executor) EnumerateNodes(ctx context.Context) NodeEnumeration {
	e.mu.RLock()
	engines := make(map[EngineType]Engine, len(e.engines))
	types := make([]EngineType, 0, len(e.engines))
	for et, eng := range e.engines {
		engines[et] = eng
		types = append(types, et)
	}
	e.mu.RUnlock()
	sort.Slice(types, func(i, j int) bool { return types[i] < types[j] })
	report := NodeEnumeration{
		Nodes: make([]*NodeInfo, 0), Errors: make([]EngineEnumerationError, 0),
		RegisteredEngines: len(types), UnregisteredEngines: make([]EngineType, 0),
	}
	for _, et := range AllEngines {
		if _, ok := engines[et]; !ok {
			report.UnregisteredEngines = append(report.UnregisteredEngines, et)
		}
	}
	for _, et := range types {
		eng := engines[et]
		if err := ctx.Err(); err != nil {
			report.Errors = append(report.Errors, EngineEnumerationError{Engine: et, Error: err.Error()})
			continue
		}
		nodes, err := eng.ListNodes(ctx)
		invalid := false
		seen := make(map[string]bool)
		for _, n := range nodes {
			if n == nil || n.ID == "" || n.Engine != et || seen[n.ID] {
				invalid = true
				continue
			}
			seen[n.ID] = true
			report.Nodes = append(report.Nodes, n)
		}
		if err != nil {
			report.Errors = append(report.Errors, EngineEnumerationError{Engine: et, Error: err.Error()})
		} else if invalid {
			report.Errors = append(report.Errors, EngineEnumerationError{Engine: et, Error: "invalid, mismatched, or duplicate node inventory"})
		} else {
			report.ObservedEngines++
		}
	}
	return report
}

// ListAllNodes returns known nodes and an explicit partial-enumeration error.
func (e *Executor) ListAllNodes(ctx context.Context) ([]*NodeInfo, error) {
	report := e.EnumerateNodes(ctx)
	if len(report.Errors) != 0 {
		return report.Nodes, &EnumerationError{Failures: report.Errors}
	}
	return report.Nodes, nil
}

// SlotManager returns the slot manager.
func (e *Executor) SlotManager() *SlotManager { return e.slotManager }

// BandwidthPool returns the bandwidth pool.
func (e *Executor) BandwidthPool() *BandwidthPool { return e.pool }

// ── JSON Helpers ──

// ConnectRequest is the JSON shape for an API connect call.
type ConnectRequest struct {
	Engine EngineType  `json:"engine"`
	Creds  Credentials `json:"creds"`
	Name   string      `json:"name,omitempty"`
}

// ConnectResponse is the JSON shape returned on connect.
type ConnectResponse struct {
	Success bool      `json:"success"`
	Node    *NodeInfo `json:"node,omitempty"`
	Error   string    `json:"error,omitempty"`
}

// MarshalJSON implements json.Marshaler for ConnectResponse.
func (r ConnectResponse) MarshalJSON() ([]byte, error) {
	type Alias ConnectResponse
	return json.Marshal(Alias(r))
}

// ExecRequest is the JSON shape for an exec API call.
type ExecRequest struct {
	NodeID  string `json:"node_id"`
	Command string `json:"command"`
	Timeout string `json:"timeout,omitempty"` // Go duration string
}

// safeSlice safely extracts a substring without panicking on bounds.
func safeSlice(s string, start, end int) string {
	if start < 0 {
		start = 0
	}
	if start > len(s) {
		return ""
	}
	if end > len(s) {
		end = len(s)
	}
	if end <= start {
		return ""
	}
	return s[start:end]
}
