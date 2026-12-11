// Package storage provides circuit-aware file replication and external storage
// connectors (Google Drive, S3, DB, WebDAV) for the distributed single-OS mesh.
package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/omega-vps/protocol"
)

// ── External Storage Connectors ──
// These let you mount Google Drive, S3, databases, or WebDAV into the mesh.
// Once mounted, any node in your circuit can access the storage as if it's local.

// ConnectorState tracks a mounted external storage.
type ConnectorState struct {
	Mount     protocol.StorageMount
	NodeID    string // which node the mount is on
	Status    string // "mounting", "mounted", "error", "unmounted"
	MountedAt time.Time
	ErrorMsg  string
}

// ConnectorManager manages external storage mounts across the mesh.
type ConnectorManager struct {
	mu     sync.RWMutex
	mounts map[string]*ConnectorState // mountID → state
}

// NewConnectorManager creates a storage connector manager.
func NewConnectorManager() *ConnectorManager {
	return &ConnectorManager{
		mounts: make(map[string]*ConnectorState),
	}
}

// Mount registers and mounts an external storage source.
func (cm *ConnectorManager) Mount(mount protocol.StorageMount, nodeID string) (*ConnectorState, error) {
	slog.Info("Mounting storage", "id", mount.ID, "driver", mount.Driver, "node", nodeID, "mount_point", mount.MountPoint)

	state := &ConnectorState{
		Mount:     mount,
		NodeID:    nodeID,
		Status:    "mounting",
		MountedAt: time.Now(),
	}

	// Validate driver
	switch mount.Driver {
	case protocol.StorageGoogleDrive:
		if err := cm.mountGoogleDrive(state); err != nil {
			state.Status = "error"
			state.ErrorMsg = err.Error()
			return state, err
		}
	case protocol.StorageS3:
		if err := cm.mountS3(state); err != nil {
			state.Status = "error"
			state.ErrorMsg = err.Error()
			return state, err
		}
	case protocol.StorageWebDAV:
		if err := cm.mountWebDAV(state); err != nil {
			state.Status = "error"
			state.ErrorMsg = err.Error()
			return state, err
		}
	case protocol.StorageDB:
		if err := cm.mountDatabase(state); err != nil {
			state.Status = "error"
			state.ErrorMsg = err.Error()
			return state, err
		}
	case protocol.StorageDropbox:
		if err := cm.mountDropbox(state); err != nil {
			state.Status = "error"
			state.ErrorMsg = err.Error()
			return state, err
		}
	default:
		return nil, fmt.Errorf("unsupported storage driver: %s", mount.Driver)
	}

	state.Status = "mounted"
	cm.mu.Lock()
	cm.mounts[mount.ID] = state
	cm.mu.Unlock()

	slog.Info("Storage mounted successfully", "id", mount.ID, "driver", mount.Driver, "node", nodeID)
	return state, nil
}

// Unmount disconnects an external storage source.
func (cm *ConnectorManager) Unmount(mountID string) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	state, ok := cm.mounts[mountID]
	if !ok {
		return fmt.Errorf("mount %s not found", mountID)
	}

	slog.Info("Unmounting storage", "id", mountID, "node", state.NodeID)

	// Driver-specific teardown
	switch state.Mount.Driver {
	case protocol.StorageGoogleDrive:
		slog.Info("Unmounting Google Drive", "mount_point", state.Mount.MountPoint)
	case protocol.StorageS3:
		slog.Info("Unmounting S3", "mount_point", state.Mount.MountPoint)
	case protocol.StorageWebDAV:
		slog.Info("Unmounting WebDAV", "mount_point", state.Mount.MountPoint)
	case protocol.StorageDB:
		slog.Info("Closing DB connection", "mount_point", state.Mount.MountPoint)
	}

	state.Status = "unmounted"
	delete(cm.mounts, mountID)
	return nil
}

// GetMount returns a mount state by ID.
func (cm *ConnectorManager) GetMount(mountID string) *ConnectorState {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.mounts[mountID]
}

// ListMounts returns all active mounts.
func (cm *ConnectorManager) ListMounts() []*ConnectorState {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	out := make([]*ConnectorState, 0, len(cm.mounts))
	for _, s := range cm.mounts {
		cp := *s
		out = append(out, &cp)
	}
	return out
}

// ── Driver Implementations ──

func (cm *ConnectorManager) mountGoogleDrive(state *ConnectorState) error {
	auth := state.Mount.Auth
	clientID := auth["client_id"]
	clientSecret := auth["client_secret"]
	refreshToken := auth["refresh_token"]

	if clientID == "" || refreshToken == "" {
		// Generate auth URL for OAuth flow
		authURL := fmt.Sprintf(
			"https://accounts.google.com/o/oauth2/auth?client_id=%s&redirect_uri=urn:ietf:wg:oauth:2.0:oob&response_type=code&scope=https://www.googleapis.com/auth/drive",
			clientID,
		)
		slog.Info("Google Drive needs auth", "auth_url", authURL)
		return fmt.Errorf("google drive auth required: %s", authURL)
	}

	_ = clientSecret
	slog.Info("Google Drive mount requested", "mount_point", state.Mount.MountPoint, "client", clientID)
	return fmt.Errorf("google drive core connector disabled: use the Cell storage mount workflow")
}

func (cm *ConnectorManager) mountS3(state *ConnectorState) error {
	auth := state.Mount.Auth
	region := auth["region"]
	if region == "" {
		region = "us-east-1"
	}
	bucket := auth["bucket"]

	if bucket == "" {
		return fmt.Errorf("s3 bucket required")
	}
	slog.Info("S3 mount requested", "bucket", bucket, "region", region, "mount_point", state.Mount.MountPoint)
	return fmt.Errorf("s3 core connector disabled: use the Cell storage mount workflow")
}

func (cm *ConnectorManager) mountWebDAV(state *ConnectorState) error {
	auth := state.Mount.Auth
	url := auth["url"]
	username := auth["username"]

	if url == "" {
		return fmt.Errorf("webdav url required")
	}

	slog.Info("WebDAV mount requested", "url", url, "user", username, "mount_point", state.Mount.MountPoint)
	return fmt.Errorf("webdav core connector disabled: use the Cell storage mount workflow")
}

func (cm *ConnectorManager) mountDatabase(state *ConnectorState) error {
	auth := state.Mount.Auth
	dbType := auth["db_type"] // "postgres", "mysql", "sqlite", "mongodb"
	connStr := auth["connection_string"]
	host := auth["host"]
	port := auth["port"]
	dbName := auth["db_name"]
	username := auth["username"]

	if connStr == "" && host == "" {
		return fmt.Errorf("database connection info required (connection_string or host/port)")
	}

	if connStr == "" {
		connStr = fmt.Sprintf("%s://%s@%s:%s/%s", dbType, username, host, port, dbName)
	}

	slog.Info("DB connector requested", "type", dbType, "connection", connStr)
	return fmt.Errorf("database core connector disabled: use a Blueprint secret and Cell-side client")
}

func (cm *ConnectorManager) mountDropbox(state *ConnectorState) error {
	auth := state.Mount.Auth
	token := auth["access_token"]
	if token == "" {
		return fmt.Errorf("dropbox access_token required")
	}

	slog.Info("Dropbox mount requested", "mount_point", state.Mount.MountPoint)
	return fmt.Errorf("dropbox core connector disabled: use the Cell storage mount workflow")
}

// ── Serialization ──

// MountConfig is saved to the database to persist mounts across restarts.
type MountConfig struct {
	Mounts []protocol.StorageMount `json:"mounts"`
}

// SaveMounts serializes all mounts to JSON for persistence.
func (cm *ConnectorManager) SaveMounts() ([]byte, error) {
	cm.mu.RLock()
	defer cm.mu.RUnlock()

	mounts := make([]protocol.StorageMount, 0, len(cm.mounts))
	for _, s := range cm.mounts {
		mounts = append(mounts, s.Mount)
	}
	return json.Marshal(MountConfig{Mounts: mounts})
}

// LoadMounts deserializes and re-mounts saved storage connections.
func (cm *ConnectorManager) LoadMounts(data []byte) error {
	var cfg MountConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return err
	}

	var failures []error
	for _, m := range cfg.Mounts {
		_, err := cm.Mount(m, "default")
		if err != nil {
			slog.Error("Failed to re-mount storage", "id", m.ID, "err", err)
			failures = append(failures, fmt.Errorf("mount %s: %w", m.ID, err))
		}
	}
	return errors.Join(failures...)
}
