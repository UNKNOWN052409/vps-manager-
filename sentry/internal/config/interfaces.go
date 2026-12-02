// Package config provides a unified configuration manager.
// Supports: local config file, environment variables, profiles, hot reload.
// All existing SENTRY_*, NEXUS_*, FABRIC_* env vars are read as overrides.
package config

import (
	"context"
	"time"
)

// Provider defines how configuration values are sourced.
type Provider interface {
	// Get returns a config value by key.
	Get(key string) (string, bool)
	// Set sets a config value (for overrides/profiles).
	Set(key, value string)
	// All returns all keys.
	All() map[string]string
	// Name returns the provider name for debugging.
	Name() string
}

// Source is a configuration source (file, env, remote).
type Source interface {
	// Load returns key-value pairs from this source.
	Load() (map[string]string, error)
	// Watch returns a channel that receives reload signals.
	Watch(ctx context.Context) <-chan struct{}
	// Priority returns the source priority (higher wins).
	Priority() int
}

// Manager controls all configuration sources and profiles.
type Manager interface {
	// Get returns a resolved configuration value.
	Get(key string) string
	// GetInt returns an int configuration value.
	GetInt(key string) int
	// GetDuration returns a duration configuration value.
	GetDuration(key string) time.Duration
	// GetBool returns a boolean configuration value.
	GetBool(key string) bool

	// GetWithDefault returns value or fallback.
	GetWithDefault(key, fallback string) string

	// Set sets an override value (highest priority).
	Set(key, value string)

	// Profile returns the active profile name.
	Profile() string
	// SetProfile switches to a different profile.
	SetProfile(name string)

	// RegisterSource adds a configuration source.
	RegisterSource(s Source)

	// OnChange registers a callback for config changes.
	OnChange(fn func(old, new map[string]string))

	// Snapshot returns a copy of the current config.
	Snapshot() map[string]string

	// Reload triggers a reload of all sources.
	Reload(ctx context.Context) error
}

// Known config keys.
const (
	KeyNodeID        = "node_id"
	KeyAuthToken     = "auth_token"
	KeyNexusAddr     = "nexus_addr"
	KeyNodeGroup     = "node_group"
	KeyProxyPort     = "proxy_port"
	KeyStoragePort   = "storage_port"
	KeyStorageDir    = "storage_dir"
	KeyProbePort     = "probe_port"
	KeyOffering      = "offering"
	KeyServices      = "services"
	KeyTLSInsecure   = "tls_insecure"
	KeyTLSCert       = "tls_cert"
	KeyTLSKey        = "tls_key"
	KeyDisableProxy  = "disable_proxy"
	KeyDisableStorage = "disable_storage"
	KeyExecWhitelist = "exec_whitelist"
	KeyTrustedExec   = "trusted_exec"
	KeyLogLevel      = "log_level"
	KeyLogFormat     = "log_format"
	KeyHeartbeatInterval = "heartbeat_interval"
	KeyReconnectBase     = "reconnect_base"
	KeyReconnectMax      = "reconnect_max"

	// Env var names for backward compatibility.
	EnvNodeID        = "SENTRY_NODE_ID"
	EnvAuthToken     = "NEXUS_AUTH_TOKEN"
	EnvNexusAddr     = "NEXUS_ADDR"
	EnvNodeGroup     = "SENTRY_GROUP"
	EnvOffering      = "SENTRY_OFFERING"
	EnvServices      = "SENTRY_SERVICES"
	EnvProxyPort     = "SENTRY_PROXY_PORT"
	EnvStoragePort   = "SENTRY_STORAGE_PORT"
	EnvStorageDir    = "SENTRY_STORAGE_DIR"
	EnvProbePort     = "SENTRY_PROBE_PORT"
	EnvTLSInsecure   = "SENTRY_TLS_INSECURE"
	EnvFabricTLSInsecure = "FABRIC_TLS_INSECURE"
	EnvTLSCert       = "SENTRY_TLS_CERT"
	EnvTLSKey        = "SENTRY_TLS_KEY"
	EnvDisableProxy  = "SENTRY_DISABLE_PROXY"
	EnvDisableStorage = "SENTRY_DISABLE_STORAGE"
	EnvExecWhitelist = "SENTRY_EXEC_WHITELIST"
	EnvTrustedExec   = "FABRIC_TRUSTED_EXEC"
	EnvCellMirror    = "FABRIC_CELL_MIRROR"
)
