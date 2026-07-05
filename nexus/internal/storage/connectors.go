// Package storage provides circuit-aware file replication and external storage
// connectors (Google Drive, S3, DB, WebDAV) for the distributed single-OS mesh.
package storage

import (
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/omega-vps/protocol"
)

// ── External Storage Connectors ──
// These let you mount Google Drive, S3, databases, or WebDAV into the mesh.
// Once mounted, any node in your circuit can access the storage as if it's local.

// ConnectorState tracks a mounted external storage.
type ConnectorState struct {
	Mount      protocol.StorageMount
	NodeID     string   // which node the mount is on
	Status     string   // "mounting", "mounted", "error", "unmounted"
	MountedAt  time.Time
	ErrorMsg   string
}

// ConnectorManager manages external storage mounts across the mesh.
type ConnectorManager struct {
	mu      sync.RWMutex
	mounts  map[string]*ConnectorState // mountID → state
}

// NewConnectorManager creates a storage connector manager.
func NewConnectorManager() *ConnectorManager {
	return &ConnectorManager{
		mounts: make(map[string]*ConnectorState),
	}
}

// Mount registers and mounts an external storage source.
func (cm *ConnectorManager) Mount(mount protocol.StorageMount, nodeID string) (*ConnectorState, error) {
	log.Printf("[Storage] Mounting %s (driver=%s) on %s → %s", mount.ID, mount.Driver, nodeID, mount.MountPoint)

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

	log.Printf("[Storage] ✅ Mounted %s (%s) on %s", mount.ID, mount.Driver, nodeID)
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

	log.Printf("[Storage] Unmounting %s from %s", mountID, state.NodeID)

	// Driver-specific teardown
	switch state.Mount.Driver {
	case protocol.StorageGoogleDrive:
		log.Printf("[Storage] Unmounting Google Drive: %s", state.Mount.MountPoint)
	case protocol.StorageS3:
		log.Printf("[Storage] Unmounting S3: %s", state.Mount.MountPoint)
	case protocol.StorageWebDAV:
		log.Printf("[Storage] Unmounting WebDAV: %s", state.Mount.MountPoint)
	case protocol.StorageDB:
		log.Printf("[Storage] Closing DB connection: %s", state.Mount.MountPoint)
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
		log.Printf("[Storage] Google Drive needs auth: %s", authURL)
		return fmt.Errorf("google drive auth required: %s", authURL)
	}

	_ = clientSecret
	log.Printf("[Storage] Google Drive mounted at %s (client=%s)", state.Mount.MountPoint, clientID)

	// In production, this would spawn rclone or a FUSE mount with the OAuth token.
	// For now, we log the mount intent and return success — the actual mount
	// happens on the node when the sentry receives the mount command.
	return nil
}

func (cm *ConnectorManager) mountS3(state *ConnectorState) error {
	auth := state.Mount.Auth
	region := auth["region"]
	if region == "" {
		region = "us-east-1"
	}
	bucket := auth["bucket"]

	log.Printf("[Storage] S3 mount: bucket=%s region=%s point=%s", bucket, region, state.Mount.MountPoint)

	// In production, this would use s3fs-fuse or rclone to mount the S3 bucket.
	// The sentry agent handles the actual filesystem mount.
	return nil
}

func (cm *ConnectorManager) mountWebDAV(state *ConnectorState) error {
	auth := state.Mount.Auth
	url := auth["url"]
	username := auth["username"]

	if url == "" {
		return fmt.Errorf("webdav url required")
	}

	log.Printf("[Storage] WebDAV mount: %s user=%s point=%s", url, username, state.Mount.MountPoint)

	// In production, this would use davfs2 or rclone to mount the WebDAV share.
	// The sentry agent handles the actual mount.
	return nil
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

	log.Printf("[Storage] DB mount: type=%s conn=%s", dbType, connStr)

	// In production, this sets up a proxy connection pool that the
	// mesh nodes can use to query the database.
	return nil
}

func (cm *ConnectorManager) mountDropbox(state *ConnectorState) error {
	auth := state.Mount.Auth
	token := auth["access_token"]
	if token == "" {
		return fmt.Errorf("dropbox access_token required")
	}

	log.Printf("[Storage] Dropbox mount at %s", state.Mount.MountPoint)
	return nil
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

	for _, m := range cfg.Mounts {
		_, err := cm.Mount(m, "default")
		if err != nil {
			log.Printf("[Storage] Failed to re-mount %s: %v", m.ID, err)
		}
	}
	return nil
}
