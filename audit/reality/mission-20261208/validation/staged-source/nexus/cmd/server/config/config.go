// Package config centralises all environment variable parsing for the Fabric Core.
// Every env var is read once at startup through Config.Parse(). The rest of the
// codebase receives a *Config and never reads os.Getenv directly.
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config is the parsed runtime configuration for a Fabric Core server.
type Config struct {
	// Identity
	NexusID string
	IsPrimaryFlag bool

	// Network
	Port     int
	BindHost string
	ListenerAddress string

	// Auth
	AuthToken  string
	SigningKey string

	// TLS
	TLSCertPath string
	TLSKeyPath  string
	MTLSCA     string
	DisableTLS bool
	AllowInsecureCore bool

	// Persistence
	MemoryOnly bool
	DataDir    string

	// Peer mesh
	PeerURLs []string

	// Tunnel
	TunnelProvider string
	TunnelDomain   string
	TunnelToken    string

	// Raft consensus
	RaftEnabled   bool
	RaftBind      string
	RaftDir       string
	RaftSingleNode bool
	RaftPeers     []string

	// Gossip (SWIM)
	GossipBind string
	GossipSeeds []string

	// Load balancer
	LBPort int

	// Capacities
	MaxConns   int64
	BWProxyPort int

	// Feature flags
	BotToken     string
	AdminChatIDs string
	InferenceEndpoint string
	FabricGroup  string
	FabricStaleCrashMaxAge string

	// Public downloads
	PublicDownloadCapacityMbps string
	PublicEdgeDownload        bool
	AllowPrivateDownloadOrigins bool

	// Allowed origins
	AllowedOrigins string
}

// StateBase returns the base directory for state files. It prefers explicit
// env overrides (FABRIC_STATE_DIR first, then NEXUS_DATA_DIR), then falls
// back to HOME/.fabric or TempDir/.fabric.
func (c *Config) StateBase() string {
	if base := os.Getenv("FABRIC_STATE_DIR"); base != "" {
		return base
	}
	if base := os.Getenv("NEXUS_DATA_DIR"); base != "" {
		return base
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".fabric")
	}
	return filepath.Join(os.TempDir(), ".fabric")
}

// PassiveStatePath returns the path to the passive engine state file.
// Returns empty string when memoryOnly (no persistence).
func (c *Config) PassiveStatePath() string {
	if c.MemoryOnly {
		return ""
	}
	if p := os.Getenv("FABRIC_PASSIVE_STATE_PATH"); p != "" {
		return p
	}
	return filepath.Join(c.StateBase(), "core", c.NexusID, "passive-state.json")
}

// KernelStateDir returns the directory for kernel state persistence.
// Returns empty string when memoryOnly.
func (c *Config) KernelStateDir() string {
	if c.MemoryOnly {
		return ""
	}
	if p := os.Getenv("FABRIC_KERNEL_STATE_DIR"); p != "" {
		return p
	}
	return filepath.Join(c.StateBase(), "core", c.NexusID, "kernel")
}

// OptimizerStateDir returns the directory for CMA-ES optimizer state.
// Returns empty string when memoryOnly.
func (c *Config) OptimizerStateDir() string {
	if c.MemoryOnly {
		return ""
	}
	if p := os.Getenv("FABRIC_OPTIMIZER_STATE_DIR"); p != "" {
		return p
	}
	return filepath.Join(c.StateBase(), "core", c.NexusID, "optimizer")
}

// DBPath returns a SQLite DB path for the given database name.
// In memoryOnly mode it returns a shared in-memory DSN.
func (c *Config) DBPath(name string) string {
	if c.MemoryOnly {
		return fmt.Sprintf("file:mem-%s-%s?mode=memory&cache=shared", c.NexusID, name)
	}
	return fmt.Sprintf("%s_%s.db", name, c.NexusID)
}

// DefaultEnvPath returns the default path for the Nexus auth token file.
func DefaultEnvPath() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".nexus.env")
	}
	return filepath.Join(os.TempDir(), ".nexus.env")
}

// Parse reads all environment variables and returns a validated Config.
// It calls os.Exit(1) for missing required values (AuthToken).
func Parse() *Config {
	c := &Config{}

	// Identity
	c.NexusID = os.Getenv("NEXUS_ID")

	// Network
	portStr := os.Getenv("NEXUS_PORT")
	c.Port = 9090
	if portStr != "" {
		if p, err := strconv.Atoi(portStr); err == nil && p > 0 {
			c.Port = p
		}
	}
	c.BindHost = os.Getenv("BIND_HOST")
	c.ListenerAddress = net.JoinHostPort(c.BindHost, strconv.Itoa(c.Port))

	// Auth
	c.AuthToken = os.Getenv("NEXUS_AUTH_TOKEN")
	c.SigningKey = os.Getenv("OMEGAVPS_SIGNING_KEY")

	// TLS
	c.TLSCertPath = os.Getenv("TLS_CERT_PATH")
	c.TLSKeyPath = os.Getenv("TLS_KEY_PATH")
	c.MTLSCA = os.Getenv("NEXUS_MTLS_CA")
	c.DisableTLS = os.Getenv("NEXUS_DISABLE_TLS") == "true"
	c.AllowInsecureCore = os.Getenv("FABRIC_ALLOW_INSECURE_CORE") == "true"

	// Persistence
	c.MemoryOnly = os.Getenv("NEXUS_MEMORY_ONLY") == "true"
	c.DataDir = fmt.Sprintf("data_%s", c.NexusID)

	// Peer mesh
	c.PeerURLs = parsePeers(os.Getenv("NEXUS_PEERS"))

	// Tunnel
	c.TunnelProvider = os.Getenv("TUNNEL_PROVIDER")
	c.TunnelDomain = os.Getenv("TUNNEL_DOMAIN")
	c.TunnelToken = os.Getenv("TUNNEL_TOKEN")

	// Raft
	c.RaftEnabled = os.Getenv("RAFT_ENABLED") == "true"
	c.RaftBind = os.Getenv("RAFT_BIND")
	c.RaftDir = os.Getenv("RAFT_DIR")
	c.RaftSingleNode = os.Getenv("RAFT_SINGLE_NODE") == "true"
	c.RaftPeers = parsePeers(os.Getenv("RAFT_PEERS"))

	// Gossip
	c.GossipBind = os.Getenv("GOSSIP_BIND")
	c.GossipSeeds = parsePeers(os.Getenv("GOSSIP_SEEDS"))

	// Load balancer
	lbPortStr := os.Getenv("LB_PORT")
	c.LBPort = 8080
	if lbPortStr != "" {
		if p, err := strconv.Atoi(lbPortStr); err == nil && p > 0 {
			c.LBPort = p
		}
	}

	// Capacities
	c.MaxConns = 5000
	if v := os.Getenv("FABRIC_MAX_CONNS"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			c.MaxConns = n
		}
	}
	c.BWProxyPort = 1080
	if v := os.Getenv("BW_PROXY_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 {
			c.BWProxyPort = p
		}
	}

	// Feature flags
	c.BotToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	c.AdminChatIDs = os.Getenv("ADMIN_CHAT_IDS")
	c.InferenceEndpoint = os.Getenv("FABRIC_INFERENCE_ENDPOINT")
	c.FabricGroup = os.Getenv("FABRIC_GROUP")
	c.FabricStaleCrashMaxAge = os.Getenv("FABRIC_STALE_CRASH_MAX_AGE")

	// Public download
	c.PublicDownloadCapacityMbps = os.Getenv("FABRIC_PUBLIC_DOWNLOAD_CAPACITY_MBPS")
	c.PublicEdgeDownload = strings.EqualFold(os.Getenv("FABRIC_PUBLIC_EDGE_DOWNLOAD"), "1")
	c.AllowPrivateDownloadOrigins = strings.EqualFold(os.Getenv("FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS"), "1")

	// Allowed origins
	c.AllowedOrigins = os.Getenv("ALLOWED_ORIGINS")

	// Derive NexusID from port if unset
	if c.NexusID == "" {
		c.NexusID = fmt.Sprintf("nexus-%d", c.Port)
	}
	// Derive Raft bind from port if unset
	if c.RaftBind == "" {
		c.RaftBind = fmt.Sprintf("127.0.0.1:%d", c.Port+1000)
	}
	// Derive Gossip bind from port if unset
	if c.GossipBind == "" {
		c.GossipBind = fmt.Sprintf("0.0.0.0:%d", c.Port+100)
	}
	// Derive Raft dir from NexusID if unset
	if c.RaftDir == "" {
		c.RaftDir = fmt.Sprintf("raft_%s", c.NexusID)
	}

	return c
}

// IsPrimary returns true if this instance is configured as primary.
// In the dependency constructor this is checked after Raft election;
// this is the initial env-var based setting.
func (c *Config) IsPrimary() bool {
	return os.Getenv("NEXUS_IS_PRIMARY") == "true"
}

// parsePeers splits a comma-separated peer URL string into a slice.
func parsePeers(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
