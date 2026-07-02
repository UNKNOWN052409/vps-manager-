// Package protocol defines the wire types shared between Nexus and Sentry.
// Both sides import this package so the protocol is defined once.
package protocol

import "encoding/json"

// Envelope wraps every message on the WebSocket.
type Envelope struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// ── Sentry → Nexus ──

// ServiceAdvert tells the Nexus what service a VPS runs and on what port.
type ServiceAdvert struct {
	Name string `json:"name"` // "web", "api", "db", etc.
	Port int    `json:"port"` // 8080, 3000, 5432, etc.
}

// Heartbeat is sent periodically from Sentry to Nexus.
type Heartbeat struct {
	NodeID    string         `json:"node_id"`
	CPU       float64        `json:"cpu"`        // percent
	RAM       float64        `json:"ram"`        // MB used
	RAMTotal  float64        `json:"ram_total"`  // MB total
	Disk      uint64         `json:"disk"`       // MB free
	DiskTotal uint64         `json:"disk_total"` // MB total
	NetSent   uint64         `json:"net_sent"`   // bytes since last heartbeat
	NetRecv   uint64         `json:"net_recv"`   // bytes since last heartbeat
	Uptime    uint64         `json:"uptime"`     // seconds
	Load1     float64        `json:"load_1"`     // 1m load average
	Load5     float64        `json:"load_5"`     // 5m load average
	Token     string         `json:"token,omitempty"`
	NodeGroup string         `json:"node_group,omitempty"` // tag/group name
	Platform  string         `json:"platform,omitempty"`   // "linux", "windows"
	Distro    string         `json:"distro,omitempty"`     // "ubuntu 22.04", "windows server 2022"
	Arch      string         `json:"arch,omitempty"`       // "amd64", "arm64"
	Services  []ServiceAdvert `json:"services,omitempty"`  // services this VPS runs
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

// ── Nexus → Sentry ──

// Command tells a Sentry to perform an action.
type Command struct {
	CmdID  string            `json:"cmd_id"`
	Action string            `json:"action"` // "restart_service", "optimize", "shutdown", "update_config", "exec"
	Params map[string]string `json:"params,omitempty"`
}

// ── Helpers ──

func NewEnvelope(typ string, v interface{}) Envelope {
	data, _ := json.Marshal(v)
	return Envelope{Type: typ, Data: data}
}

func MarshalEnv(env Envelope) []byte {
	data, _ := json.Marshal(env)
	return data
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

const (
	TypeHeartbeat = "heartbeat"
	TypeShutdown  = "shutdown"
	TypeCommand   = "command"
	TypeResult    = "cmd_result"
)
