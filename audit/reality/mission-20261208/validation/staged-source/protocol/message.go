// Package protocol defines the wire types shared between Core and Sentinel.
// Both sides import this package so the protocol is defined once.
package protocol

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"
)

// ── Resource Offering ──
// Every node declares what resources it contributes to the mesh.

// OfferingType describes what a node primarily contributes.
type OfferingType string

const (
	OfferingFull      OfferingType = "full"      // CPU + RAM + BW + optionally GPU
	OfferingCPU       OfferingType = "cpu"       // compute only
	OfferingGPU       OfferingType = "gpu"       // GPU only
	OfferingBandwidth OfferingType = "bandwidth" // bandwidth only
	OfferingStorage   OfferingType = "storage"   // storage only
)

// Offering describes the resources a node contributes to the mesh Reservoir.
type Offering struct {
	Type     OfferingType      `json:"type"` // "full", "cpu", "gpu", "bandwidth", "storage"
	CPUCores int               `json:"cpu_cores,omitempty"`
	CPUGHz   float64           `json:"cpu_ghz,omitempty"`
	RAMGB    float64           `json:"ram_gb,omitempty"`
	GPUs     int               `json:"gpus,omitempty"`
	GPUModel string            `json:"gpu_model,omitempty"`
	VRAMGB   float64           `json:"vram_gb,omitempty"`
	DiskGB   uint64            `json:"disk_gb,omitempty"`
	BWGB     uint64            `json:"bw_gb,omitempty"`    // GB per month
	Capacity *CapacityEnvelope `json:"capacity,omitempty"` // visible bounds with explicit uncertainty
}

// Envelope wraps every message on the WebSocket.
type Envelope struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// ── Sentinel → Core ──

// ServiceAdvert tells the Core what service a Node runs and on what port.
type ServiceAdvert struct {
	Name string `json:"name"` // "web", "api", "db", etc.
	Port int    `json:"port"` // 8080, 3000, 5432, etc.
}

// Heartbeat is sent periodically from Sentinel to Core.
type Heartbeat struct {
	NodeID    string           `json:"node_id"`
	CPU       float64          `json:"cpu"`        // percent
	RAM       float64          `json:"ram"`        // MB used
	RAMTotal  float64          `json:"ram_total"`  // MB total
	Disk      uint64           `json:"disk"`       // MB free
	DiskTotal uint64           `json:"disk_total"` // MB total
	NetSent   uint64           `json:"net_sent"`   // bytes since last heartbeat
	NetRecv   uint64           `json:"net_recv"`   // bytes since last heartbeat
	Uptime    uint64           `json:"uptime"`     // seconds
	Load1     float64          `json:"load_1"`     // 1m load average
	Load5     float64          `json:"load_5"`     // 5m load average
	Token     string           `json:"token,omitempty"`
	NodeGroup string           `json:"node_group,omitempty"` // circuit/group name
	Platform  string           `json:"platform,omitempty"`   // "linux", "windows"
	Distro    string           `json:"distro,omitempty"`     // "ubuntu 22.04", "windows server 2022"
	Arch      string           `json:"arch,omitempty"`       // "amd64", "arm64"
	Services  []ServiceAdvert  `json:"services,omitempty"`   // services this node runs
	Offering  *Offering        `json:"offering,omitempty"`   // resource contribution (set once)
	Sample    *HeartbeatSample `json:"sample,omitempty"`     // nil for legacy/unknown measurements
}

// HeartbeatSample records measurement provenance, independently of receipt/liveness.
// A nil sample or an absent Valid key means unknown; a present false key is invalid.
// A valid zero is measured data. AtUnixMS is the original collection time, and
// NetworkWindowMS is the actual interval ending at that time for the byte deltas.
type HeartbeatSample struct {
	AtUnixMS        int64             `json:"at_unix_ms"`
	NetworkWindowMS int64             `json:"network_window_ms,omitempty"`
	Source          string            `json:"source"`
	Valid           map[string]bool   `json:"valid"`
	Errors          map[string]string `json:"errors,omitempty"`
}

const (
	HeartbeatSourceHostOS  = "host_os"
	HeartbeatSourceUnknown = "unknown"
	// Bound duration conversion at consumers without imposing a sampling cadence.
	MaxHeartbeatNetworkWindowMS int64 = (1<<63 - 1) / int64(time.Millisecond)
)

// CloneHeartbeatSample returns an independent, bounded, conservative copy for
// storage/forwarding. Only cpu, ram, disk, network, load and uptime keys survive.
// Source and error text are allowlisted categories; raw probe errors are never
// copied. Unknown source/missing time cannot support a validity claim. Conflicting
// errors invalidate that metric. Invalid network windows cannot be usable zeros.
// This never substitutes receipt time, infers legacy validity, or decides freshness.
// The caller must own the input maps while cloning them.
func CloneHeartbeatSample(sample *HeartbeatSample) *HeartbeatSample {
	if sample == nil {
		return nil
	}
	out := &HeartbeatSample{AtUnixMS: sample.AtUnixMS, Source: HeartbeatSourceUnknown}
	if out.AtUnixMS < 0 {
		out.AtUnixMS = 0
	}
	if sample.Source == HeartbeatSourceHostOS {
		out.Source = HeartbeatSourceHostOS
	}
	for _, key := range [...]string{"cpu", "ram", "disk", "network", "load", "uptime"} {
		valid, known := sample.Valid[key]
		if !known {
			continue
		}
		category := ""
		if raw := sample.Errors[key]; raw != "" {
			switch raw {
			case "probe_failed", "empty_result", "baseline_unavailable", "counter_reset", "invalid_window", "unsupported":
				category = raw
			default:
				category = "probe_failed"
			}
			valid = false
		}
		if valid && out.Source != HeartbeatSourceHostOS {
			valid, category = false, "unsupported"
		}
		if valid && out.AtUnixMS <= 0 {
			valid, category = false, "probe_failed"
		}
		if key == "network" && valid {
			if sample.NetworkWindowMS <= 0 || sample.NetworkWindowMS > MaxHeartbeatNetworkWindowMS {
				valid, category = false, "invalid_window"
			} else {
				out.NetworkWindowMS = sample.NetworkWindowMS
			}
		}
		if out.Valid == nil {
			out.Valid = make(map[string]bool, 6)
		}
		out.Valid[key] = valid
		if category != "" {
			if out.Errors == nil {
				out.Errors = make(map[string]string, 6)
			}
			out.Errors[key] = category
		}
	}
	return out
}

// Shutdown is sent when the Sentry is shutting down gracefully.
type Shutdown struct {
	NodeID string `json:"node_id"`
	Token  string `json:"token,omitempty"`
}

// CommandResult reports execution status back to Nexus.
type CommandResult struct {
	CmdID   string `json:"cmd_id"`
	Success bool   `json:"success"`
	Output  string `json:"output,omitempty"`
}

// TerminalSessionMsg carries PTY terminal session lifecycle and I/O between
// the agent and the core. Data is base64-encoded PTY bytes: keystrokes flow
// core→agent inside terminal_input commands, and shell output streams
// agent→core as terminal_output envelopes. Closed=true marks the shell's
// exit; no further traffic flows on that session.
type TerminalSessionMsg struct {
	SessionID string `json:"session_id"`
	Cols      int    `json:"cols,omitempty"`
	Rows      int    `json:"rows,omitempty"`
	Data      string `json:"data,omitempty"` // base64
	Closed    bool   `json:"closed,omitempty"`
}

// ProxySessionMsg carries proxy tunnel session data between the agent and
// the core — the wire shape of the SSH-replacement tunnel (ssh -D / full
// tunnel). Data is base64-encoded stream bytes in BOTH directions:
// client→agent inside proxy_input commands, agent→client as proxy_output
// envelopes. EOF=true marks the remote end closed the stream; Err is a
// human-readable dial/read failure surfaced to the client.
type ProxySessionMsg struct {
	SessionID string `json:"session_id"`
	Data      string `json:"data,omitempty"` // base64
	EOF       bool   `json:"eof,omitempty"`
	Err       string `json:"err,omitempty"`
}

// KernelTuneItem is one sysctl application outcome — honest per-item
// reporting: applied, or exactly why not (permission/unsupported/unknown).
type KernelTuneItem struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Applied bool   `json:"applied"`
	Error   string `json:"error,omitempty"`
	// SudoLine is the exact command a root operator can run to apply this
	// item manually when the agent lacks permission.
	SudoLine string `json:"sudo_line,omitempty"`
}

// KernelTuneReport aggregates the results of a kernel_tune command.
type KernelTuneReport struct {
	Profile string           `json:"profile"`
	Items   []KernelTuneItem `json:"items"`
	Applied int              `json:"applied"`
	Failed  int              `json:"failed"`
}

// ── Workload (Multi-Instance CLI Runner) ──

// WorkloadType defines what kind of workload runs on a node.
type WorkloadType string

const (
	WorkloadLightningAI WorkloadType = "lightning_ai" // Lightning AI CLI
	WorkloadColab       WorkloadType = "colab"        // Colab CLI
	WorkloadCustom      WorkloadType = "custom"       // Custom command
	WorkloadSSH         WorkloadType = "ssh"          // SSH direct connection
	WorkloadWSAgent     WorkloadType = "wsagent"      // WebSocket sentry agent
	WorkloadRender      WorkloadType = "render"       // Render farm (Blender etc.)
	WorkloadAPI         WorkloadType = "api"          // Generic GPU cloud API
	WorkloadDocker      WorkloadType = "docker"       // Remote Docker daemon
	WorkloadSandbox     WorkloadType = "sandbox"      // gVisor sandboxed container
	WorkloadTunnel      WorkloadType = "tunnel"       // Proxy/tunnel (WireGuard, FRP, ngrok)
	WorkloadVPSBridge   WorkloadType = "vps_bridge"   // VPS Bridge via APK connector
)

// WorkloadStatus tracks workload state.
type WorkloadStatus string

const (
	WorkloadDeploying WorkloadStatus = "deploying"
	WorkloadRunning   WorkloadStatus = "running"
	WorkloadStopped   WorkloadStatus = "stopped"
	WorkloadError     WorkloadStatus = "error"
	WorkloadRemoved   WorkloadStatus = "removed"
)

// WorkloadSpec describes a workload to deploy on a node.
type WorkloadSpec struct {
	ID        string            `json:"id"`
	NodeID    string            `json:"node_id"`
	Type      WorkloadType      `json:"type"`
	Account   string            `json:"account"`   // account label (e.g., "user-1", "acc-main")
	Creds     map[string]string `json:"creds"`     // auth tokens, API keys
	GPUIndex  int               `json:"gpu_index"` // -1 = CPU only, 0+ = specific GPU
	Resources map[string]string `json:"resources"` // additional config
	Status    WorkloadStatus    `json:"status"`
}

// ── Nexus → Sentry ──

// Command tells a Sentry to perform an action.
type Command struct {
	CmdID  string            `json:"cmd_id"`
	Action string            `json:"action"` // "restart_service", "optimize", "shutdown", "update_config", "exec", "deploy_workload", "remove_workload", "list_workloads"
	Params map[string]string `json:"params,omitempty"`
}

// ── State Event (push-based, instant state change notification) ──
// Instead of waiting for the next heartbeat, sentry pushes state changes
// the moment they happen. Heartbeat becomes a sub-second keepalive.

// StateEventType describes what changed on a node.
type StateEventType string

const (
	StateCPUHigh       StateEventType = "cpu_high"       // CPU > 90%
	StateOOM           StateEventType = "oom"            // out of memory event
	StateDiskFull      StateEventType = "disk_full"      // disk > 95%
	StateProcessCrash  StateEventType = "process_crash"  // workload process died
	StateGPUError      StateEventType = "gpu_error"      // GPU device error
	StateNetStall      StateEventType = "net_stall"      // network stalled
	StateWorkloadDone  StateEventType = "workload_done"  // workload finished
	StateWorkloadError StateEventType = "workload_error" // workload failed
	StateNodeStartup   StateEventType = "node_startup"   // node just came online
	StateNodeShutdown  StateEventType = "node_shutdown"  // node is shutting down gracefully
)

// StateEvent is pushed from Sentry to Nexus on every meaningful state change.
// Nexus processes these events immediately — no polling delay.
type StateEvent struct {
	Type      StateEventType  `json:"type"`
	NodeID    string          `json:"node_id"`
	Timestamp float64         `json:"timestamp"` // unix timestamp
	Message   string          `json:"message,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"` // event-specific payload
}

// ── Reverse Stream (universal outbound-only TCP) ──
// Core uses this to open TCP streams from inside a Cell over the already-open
// Cell→Core WebSocket. This is the universal primitive for bandwidth proxy,
// VNC, and any future service tunnel behind NAT/gVisor/Cloudflare.
type StreamFrame struct {
	StreamID string `json:"stream_id"`
	Op       string `json:"op"`                // "open", "data", "close", "error"
	Network  string `json:"network,omitempty"` // "tcp"
	Address  string `json:"address,omitempty"` // host:port for open
	DataB64  string `json:"data_b64,omitempty"`
	Error    string `json:"error,omitempty"`
}

// ── Data Channel (peer-to-peer file transfer) ──
// Sentry nodes can transfer files directly to each other without
// going through the Nexus relay. This eliminates triangle routing.

// DataChannelOffer is sent by Nexus to tell a node to open a data channel.
type DataChannelOffer struct {
	ChannelID string `json:"channel_id"`
	PeerIP    string `json:"peer_ip"`
	PeerPort  int    `json:"peer_port"`
	Token     string `json:"token"`               // auth token for the channel
	FilePath  string `json:"file_path,omitempty"` // file to send/receive
	Direction string `json:"direction"`           // "send" or "receive"
	Size      int64  `json:"size,omitempty"`      // expected transfer size
}

// DataChannelEvent reports data channel status back to Nexus.
type DataChannelEvent struct {
	ChannelID string `json:"channel_id"`
	Success   bool   `json:"success"`
	Bytes     int64  `json:"bytes,omitempty"`
	Error     string `json:"error,omitempty"`
}

// ── Stream Multiplexing ──
// Multiple commands can be in-flight on a single WebSocket connection.
// Each command gets a unique stream ID; responses are demuxed by stream ID.

type MultiplexedFrame struct {
	StreamID string          `json:"stream_id"`
	Type     string          `json:"type"` // "command", "result", "event", "heartbeat", "shutdown"
	Payload  json.RawMessage `json:"payload"`
}

func NewMultiplexedFrame(streamID, typ string, payload interface{}) MultiplexedFrame {
	data, _ := json.Marshal(payload)
	return MultiplexedFrame{StreamID: streamID, Type: typ, Payload: data}
}

// ── VPS Lifespan & Lifecycle Policy ──
// Nodes declare how long they stay alive before auto-termination.
// The scheduler uses this information for pre-emptive graceful restart.

// VPSLifespan represents the maximum lifetime of a VPS instance.
// Common values: 4h (Lightning AI free), 12h (Colab), 24h+ (paid VPS).
type VPSLifespan struct {
	MaxDuration  time.Duration `json:"max_duration"`  // max time before shutdown
	Elapsed      time.Duration `json:"elapsed"`       // time already running
	ExpectedEnd  time.Time     `json:"expected_end"`  // expected shutdown time (UTC)
	PlatformHint string        `json:"platform_hint"` // "lightning_ai", "colab", "vultr", "custom"
}

// LifecyclePolicy defines how the scheduler handles pre-emptive restarts.
type LifecyclePolicy string

const (
	LifecycleAutoRestart LifecyclePolicy = "auto_restart" // restart before expiry, redistribute load
	LifecycleDrainOnly   LifecyclePolicy = "drain_only"   // drain load, let it die gracefully
	LifecycleNoAction    LifecyclePolicy = "no_action"    // let node die naturally
)

// RestartStrategy tells the scheduler how to rotate restarts across nodes.
type RestartStrategy string

const (
	RestartSequential   RestartStrategy = "sequential"   // one by one, redistribute per restart
	RestartRolling      RestartStrategy = "rolling"      // rolling wave across groups
	RestartSimultaneous RestartStrategy = "simultaneous" // restart all at once (not recommended)
)

// LifecycleConfig is the policy config for a circuit/group.
type LifecycleConfig struct {
	Policy           LifecyclePolicy `json:"policy"`
	Strategy         RestartStrategy `json:"strategy"`
	PreWarnMinutes   int             `json:"pre_warn_minutes"`   // when to start pre-warning (default 5)
	RestartBufferSec int             `json:"restart_buffer_sec"` // gap between restarts (default 30)
	MaxDrainTimeSec  int             `json:"max_drain_time_sec"` // max wait for drain (default 60)
}

// DefaultLifecycleConfig returns sensible defaults.
func DefaultLifecycleConfig() LifecycleConfig {
	return LifecycleConfig{
		Policy:           LifecycleAutoRestart,
		Strategy:         RestartSequential,
		PreWarnMinutes:   5,
		RestartBufferSec: 30,
		MaxDrainTimeSec:  60,
	}
}

// ── Storage Mount (External Connectors) ──
// Describes an external storage source to mount on a node.

type StorageDriver string

const (
	StorageGoogleDrive StorageDriver = "google_drive"
	StorageDropbox     StorageDriver = "dropbox"
	StorageS3          StorageDriver = "s3"
	StorageWebDAV      StorageDriver = "webdav"
	StorageDB          StorageDriver = "database" // generic DB connector
	StorageLocal       StorageDriver = "local"    // local path/SSD
)

// StorageMount describes an external storage mount request.
type StorageMount struct {
	ID         string            `json:"id"`          // unique mount ID
	Driver     StorageDriver     `json:"driver"`      // "google_drive", "s3", "database", etc.
	MountPoint string            `json:"mount_point"` // where to mount (e.g., "/mnt/gdrive")
	Auth       map[string]string `json:"auth"`        // auth tokens, client IDs, secrets
	Options    map[string]string `json:"options"`     // driver-specific options
	ReadOnly   bool              `json:"read_only"`
}

// ── Client Session (Local Laptop Connector) ──
// A client is a lightweight node that proxies display/I/O between
// the local machine and the VPS mesh. It contributes no compute —
// it only consumes remote resources.

type ClientType string

const (
	ClientLaptop  ClientType = "laptop"  // local machine, thin client mode
	ClientMobile  ClientType = "mobile"  // phone/tablet
	ClientBrowser ClientType = "browser" // browser-based client
)

// ClientSession is registered when a local client connects to Nexus.
type ClientSession struct {
	ClientID         string            `json:"client_id"`
	Type             ClientType        `json:"type"`
	Name             string            `json:"name,omitempty"`
	Capabilities     []string          `json:"capabilities,omitempty"` // "display", "input", "storage", "gpu_forward"
	Auth             map[string]string `json:"auth,omitempty"`         // token, client key
	SupportedDrivers []StorageDriver   `json:"supported_drivers,omitempty"`
}

// ClientResourceRequest asks Nexus to allocate remote resources.
type ClientResourceRequest struct {
	ClientID  string          `json:"client_id"`
	Resources ResourceRequest `json:"resources"`
}

type ResourceRequest struct {
	CPUCores int      `json:"cpu_cores,omitempty"`
	RAMGB    float64  `json:"ram_gb,omitempty"`
	GPUs     int      `json:"gpus,omitempty"`
	DiskGB   uint64   `json:"disk_gb,omitempty"`
	BWGB     uint64   `json:"bw_gb,omitempty"`
	Mounts   []string `json:"mounts,omitempty"` // storage mount IDs
}

// ── Expiry Prediction (pre-emptive restart) ──

const (
	TypeHeartbeat        = "heartbeat"
	TypeShutdown         = "shutdown"
	TypeCommand          = "command"
	TypeResult           = "cmd_result"
	TypeStateEvent       = "state_event"
	TypeDataChannel      = "data_channel"
	TypeStreamFrame      = "stream_frame"
	TypeStreamData       = "stream_data" // raw binary payload for high-throughput reverse streams
	TypeMultiplexed      = "multiplexed"
	TypeClientSession    = "client_session"  // laptop client registers
	TypeClientResource   = "client_resource" // client requests resources
	TypeLifespan         = "lifespan"        // node declares its max lifetime
	TypeStorageMount     = "storage_mount"   // mount external storage
	TypeLifecycleCommand = "lifecycle_cmd"   // lifecycle management commands
	TypeTerminalOut      = "terminal_output" // agent → core push: PTY session I/O
	TypeProxyOut         = "proxy_output"    // agent → core push: proxy session data (b64)
)

// ── Assisted Helpers ──

func NewEnvelope(typ string, v interface{}) Envelope {
	data, _ := json.Marshal(v)
	return Envelope{Type: typ, Data: data}
}

func MarshalEnv(env Envelope) []byte {
	data, _ := json.Marshal(env)
	return data
}

// MarshalHeartbeat encodes a Heartbeat as an envelope.
func MarshalHeartbeat(h Heartbeat) Envelope {
	h.Sample = CloneHeartbeatSample(h.Sample)
	return NewEnvelope(TypeHeartbeat, h)
}

// MarshalShutdown encodes a Shutdown as an envelope.
func MarshalShutdown(s Shutdown) Envelope {
	return NewEnvelope(TypeShutdown, s)
}

// MarshalCommand encodes a Command as an envelope.
func MarshalCommand(c Command) Envelope {
	return NewEnvelope(TypeCommand, c)
}

// MarshalResult encodes a CommandResult as an envelope.
func MarshalResult(r CommandResult) Envelope {
	return NewEnvelope(TypeResult, r)
}

// MarshalStateEvent encodes a StateEvent as an envelope.
func MarshalStateEvent(e StateEvent) Envelope {
	return NewEnvelope(TypeStateEvent, e)
}

// MarshalClientSession encodes a ClientSession as an envelope.
func MarshalClientSession(s ClientSession) Envelope {
	return NewEnvelope(TypeClientSession, s)
}

// MarshalStorageMount encodes a StorageMount as an envelope.
func MarshalStorageMount(m StorageMount) Envelope {
	return NewEnvelope(TypeStorageMount, m)
}

// ── Binary Envelope (dual-engine) ──
// Compact binary format alongside JSON. Auto-detected on receive.
// Old clients send JSON, new clients send binary — both work.
// Format:
//   byte 0:     version (0x01)
//   bytes 1-2:  type string length (big-endian uint16)
//   bytes 3+:   type string (UTF-8)
//   next 4:     data length (big-endian uint32)
//   next N:     data payload (still JSON internally for compatibility)
//
// Negotiation: clients announce binary support via the Sec-WebSocket-Protocol
// header with value "omegavps-binary" during the WebSocket upgrade handshake.
// The server responds with "omegavps-binary" if it accepts. Once negotiated,
// all frames after the handshake use the binary format.

const binaryMagic byte = 0x01

// BinaryProtocolName is the WebSocket subprotocol name for binary mode.
const BinaryProtocolName = "omegavps-binary"

// ProtocolVersion is the current wire protocol version.
const ProtocolVersion = 1

// binaryIdentifierPrefix validates an identifier and limits it to the uint16
// byte length supported by the wire format without splitting a UTF-8 rune.
func binaryIdentifierPrefix(value string) (string, bool) {
	if !utf8.ValidString(value) {
		return "", false
	}
	const maxLen = 1<<16 - 1
	if len(value) > maxLen {
		end := maxLen
		for !utf8.RuneStart(value[end]) {
			end--
		}
		value = value[:end]
	}
	return value, true
}

// MarshalEnvBinary encodes an envelope as a compact binary frame.
// Type strings longer than 65535 bytes are truncated at a UTF-8 rune boundary.
// Data longer than the uint32 wire limit is truncated to that limit.
// It returns nil for invalid UTF-8 types or frames too large to fit in an int.
func MarshalEnvBinary(env Envelope) []byte {
	messageType, valid := binaryIdentifierPrefix(env.Type)
	if !valid {
		return nil
	}
	typeLen := len(messageType)
	dataLen := uint64(len(env.Data))
	if dataLen > 1<<32-1 {
		dataLen = 1<<32 - 1
	}
	headerLen := 7 + typeLen
	maxInt := int(^uint(0) >> 1)
	if dataLen > uint64(maxInt-headerLen) {
		return nil
	}
	payloadLen := int(dataLen)

	buf := make([]byte, headerLen+payloadLen)
	buf[0] = binaryMagic
	binary.BigEndian.PutUint16(buf[1:3], uint16(typeLen))
	copy(buf[3:3+typeLen], messageType)
	binary.BigEndian.PutUint32(buf[3+typeLen:headerLen], uint32(dataLen))
	copy(buf[headerLen:], env.Data[:payloadLen])
	return buf
}

// UnmarshalEnvBinary decodes a binary envelope frame. The declared data length
// must match all remaining bytes in the frame.
func UnmarshalEnvBinary(data []byte) (Envelope, error) {
	if len(data) < 7 {
		return Envelope{}, fmt.Errorf("binary envelope too short (%d bytes)", len(data))
	}
	if data[0] != binaryMagic {
		return Envelope{}, fmt.Errorf("bad binary magic: 0x%02x (expected 0x01)", data[0])
	}

	typeLen := int(binary.BigEndian.Uint16(data[1:3]))
	if typeLen > len(data)-7 {
		return Envelope{}, fmt.Errorf("truncated type field (need %d bytes, have %d)", 7+typeLen, len(data))
	}
	typeEnd := 3 + typeLen
	if !utf8.Valid(data[3:typeEnd]) {
		return Envelope{}, fmt.Errorf("non-UTF-8 type string")
	}

	payloadStart := typeEnd + 4
	dataLen := uint64(binary.BigEndian.Uint32(data[typeEnd:payloadStart]))
	// Compare lengths before converting or adding an untrusted uint32 to an int.
	// This also rejects trailing bytes, which are not part of a valid envelope.
	if dataLen != uint64(len(data)-payloadStart) {
		return Envelope{}, fmt.Errorf("binary envelope data length mismatch (declared %d bytes, have %d)", dataLen, len(data)-payloadStart)
	}

	return Envelope{
		Type: string(data[3:typeEnd]),
		Data: json.RawMessage(data[payloadStart:]),
	}, nil
}

// MarshalStreamDataBinary encodes high-volume stream bytes without JSON/base64.
// IDs longer than 65535 bytes are truncated at a UTF-8 rune boundary.
// It returns nil for invalid UTF-8 IDs or frames too large to fit in an int.
// Payload format inside the binary envelope:
//
//	bytes 0-1: stream ID length (big-endian uint16)
//	bytes 2+:  stream ID bytes
//	rest:      raw TCP payload
func MarshalStreamDataBinary(streamID string, payload []byte) []byte {
	streamID, valid := binaryIdentifierPrefix(streamID)
	if !valid {
		return nil
	}
	idLen := len(streamID)
	headerLen := 2 + idLen
	envelopeHeaderLen := 7 + len(TypeStreamData)
	maxInt := int(^uint(0) >> 1)
	if len(payload) > maxInt-envelopeHeaderLen-headerLen || uint64(len(payload))+uint64(headerLen) > 1<<32-1 {
		return nil
	}
	data := make([]byte, headerLen+len(payload))
	binary.BigEndian.PutUint16(data[:2], uint16(idLen))
	copy(data[2:headerLen], streamID)
	copy(data[headerLen:], payload)
	return MarshalEnvBinary(Envelope{Type: TypeStreamData, Data: json.RawMessage(data)})
}

// UnmarshalStreamDataBinary decodes a raw stream-data payload from a binary envelope.
func UnmarshalStreamDataBinary(data []byte) (string, []byte, error) {
	if len(data) < 2 {
		return "", nil, fmt.Errorf("stream data too short (%d bytes)", len(data))
	}
	idLen := int(binary.BigEndian.Uint16(data[:2]))
	if idLen > len(data)-2 {
		return "", nil, fmt.Errorf("truncated stream id (need %d bytes, have %d)", 2+idLen, len(data))
	}
	if !utf8.Valid(data[2 : 2+idLen]) {
		return "", nil, fmt.Errorf("non-UTF-8 stream id")
	}
	return string(data[2 : 2+idLen]), data[2+idLen:], nil
}

// DetectEnvelopeFormat checks whether raw bytes are JSON or binary format.
func DetectEnvelopeFormat(raw []byte) string {
	if len(raw) > 0 && raw[0] == binaryMagic {
		return "binary"
	}
	if len(raw) > 0 && (raw[0] == '{' || raw[0] == '[') {
		return "json"
	}
	return "json"
}

// IsBinaryFrame is a fast check for binary protocol detection.
func IsBinaryFrame(raw []byte) bool {
	return len(raw) > 0 && raw[0] == binaryMagic
}

func UnmarshalHeartbeat(data json.RawMessage) (Heartbeat, error) {
	var h Heartbeat
	err := json.Unmarshal(data, &h)
	return h, err
}

func UnmarshalShutdown(data json.RawMessage) (Shutdown, error) {
	var s Shutdown
	err := json.Unmarshal(data, &s)
	return s, err
}

func UnmarshalCommand(data json.RawMessage) (Command, error) {
	var c Command
	err := json.Unmarshal(data, &c)
	return c, err
}

func UnmarshalResult(data json.RawMessage) (CommandResult, error) {
	var r CommandResult
	err := json.Unmarshal(data, &r)
	return r, err
}

func UnmarshalStateEvent(data json.RawMessage) (StateEvent, error) {
	var e StateEvent
	err := json.Unmarshal(data, &e)
	return e, err
}

func UnmarshalDataChannelEvent(data json.RawMessage) (DataChannelEvent, error) {
	var d DataChannelEvent
	err := json.Unmarshal(data, &d)
	return d, err
}

func UnmarshalMultiplexedFrame(data json.RawMessage) (MultiplexedFrame, error) {
	var f MultiplexedFrame
	err := json.Unmarshal(data, &f)
	return f, err
}

// ── Runtime Spec ──
// RuntimeSpec describes a compute runtime that can be deployed on a node.
// Each maps to one of the deca engine types.

// RuntimeCaps describes runtime capabilities.
type RuntimeCaps struct {
	SupportsExec       bool `json:"supports_exec"`
	SupportsTunnel     bool `json:"supports_tunnel"`
	SupportsFiles      bool `json:"supports_files"`
	SupportsGPU        bool `json:"supports_gpu"`
	SupportsPersistent bool `json:"supports_persistent"`
	MaxConcurrent      int  `json:"max_concurrent"`
	NeedsBinaryDeploy  bool `json:"needs_binary_deploy"`
}

// RuntimeSpec defines a compute runtime and its requirements.
type RuntimeSpec struct {
	Type        WorkloadType `json:"type"`
	Name        string       `json:"name"`
	Version     string       `json:"version,omitempty"`
	Caps        RuntimeCaps  `json:"caps"`
	MinCPUCores int          `json:"min_cpu_cores,omitempty"`
	MinRAMGB    float64      `json:"min_ram_gb,omitempty"`
	MinDiskGB   uint64       `json:"min_disk_gb,omitempty"`
	RequiresGPU bool         `json:"requires_gpu,omitempty"`
	Description string       `json:"description,omitempty"`
}

// AllRuntimes returns all known runtime specs with their capabilities.
func AllRuntimes() []RuntimeSpec {
	return []RuntimeSpec{
		{Type: WorkloadSSH, Name: "SSH Direct", Version: "1.0", Description: "Connect to any SSH-accessible VPS or server", Caps: RuntimeCaps{SupportsExec: true, SupportsTunnel: true, SupportsFiles: true, SupportsPersistent: true, MaxConcurrent: 10}},
		{Type: WorkloadWSAgent, Name: "WS Agent (Sentry)", Version: "1.0", Description: "WebSocket sentry agent for full mesh participation", Caps: RuntimeCaps{SupportsExec: true, SupportsTunnel: true, SupportsFiles: true, SupportsGPU: true, SupportsPersistent: true, MaxConcurrent: 10, NeedsBinaryDeploy: true}},
		{Type: WorkloadLightningAI, Name: "Lightning AI", Version: "1.0", Description: "Lightning AI cloud GPU instances", Caps: RuntimeCaps{SupportsExec: true, SupportsTunnel: true, SupportsFiles: true, SupportsGPU: true, MaxConcurrent: 2}},
		{Type: WorkloadColab, Name: "Google Colab", Version: "1.0", Description: "Google Colab notebook runtimes", Caps: RuntimeCaps{SupportsExec: true, SupportsFiles: true, SupportsGPU: true, MaxConcurrent: 2}},
		{Type: WorkloadRender, Name: "Render Farm", Version: "1.0", Description: "Render farm (Blender, Cycles, etc.)", Caps: RuntimeCaps{SupportsExec: true, SupportsFiles: true, SupportsGPU: true, SupportsPersistent: true, MaxConcurrent: 10}},
		{Type: WorkloadCustom, Name: "Custom Script", Version: "1.0", Description: "User-provided script or binary", Caps: RuntimeCaps{SupportsExec: true, SupportsTunnel: true, SupportsFiles: true, SupportsPersistent: true, MaxConcurrent: 5}},
		{Type: WorkloadAPI, Name: "Cloud GPU API", Version: "1.0", Description: "Generic GPU cloud provider API (Vast, RunPod, TensorDock, etc.)", Caps: RuntimeCaps{SupportsExec: true, SupportsTunnel: true, SupportsFiles: true, SupportsGPU: true, SupportsPersistent: true, MaxConcurrent: 0}},
		{Type: WorkloadDocker, Name: "Docker Remote", Version: "1.0", Description: "Remote Docker daemon — deploy and exec containers", Caps: RuntimeCaps{SupportsExec: true, SupportsTunnel: true, SupportsFiles: true, SupportsGPU: true, SupportsPersistent: true, MaxConcurrent: 5}},
		{Type: WorkloadSandbox, Name: "gVisor Sandbox", Version: "1.0", Description: "gVisor sandboxed container for secure execution", Caps: RuntimeCaps{SupportsExec: true, SupportsTunnel: true, SupportsFiles: true, MaxConcurrent: 5}},
		{Type: WorkloadTunnel, Name: "Proxy/Tunnel", Version: "1.0", Description: "WireGuard, FRP, ngrok, or Tailscale tunnel endpoint", Caps: RuntimeCaps{SupportsTunnel: true, SupportsPersistent: true, MaxConcurrent: 10}},
		{Type: WorkloadVPSBridge, Name: "VPS Bridge", Version: "1.0", Description: "APK/VPN tunnel VPS connector — connect any VPS via tunnel", Caps: RuntimeCaps{SupportsExec: true, SupportsTunnel: true, SupportsPersistent: true, MaxConcurrent: 10, NeedsBinaryDeploy: true}},
	}
}

// GetRuntime returns the spec for a workload type.
func GetRuntime(t WorkloadType) *RuntimeSpec {
	for _, r := range AllRuntimes() {
		if r.Type == t {
			return &r
		}
	}
	return nil
}
