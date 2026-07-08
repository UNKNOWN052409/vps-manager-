package mount

import (
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/omega-vps/protocol"
)

// MountTarget describes what's mounted where.
type MountTarget struct {
	ID         string                 `json:"id"`
	Driver     protocol.StorageDriver `json:"driver"`
	NodeID     string                 `json:"node_id"`    // VPS node serving the files
	MountPath  string                 `json:"mount_path"` // local path (client side)
	RemoteDir  string                 `json:"remote_dir"` // remote directory being served
	FileServer *FileServer            `json:"-"`          // the running server
	Port       int                    `json:"port"`
	AuthToken  string                 `json:"auth_token,omitempty"`
	Status     string                 `json:"status"` // "mounting", "mounted", "error"
	CreatedAt  time.Time              `json:"created_at"`
}

// MountManager manages file servers + OS mounts across the mesh.
// Each VPS node can run a FileServer; clients mount it using our
// own FUSE filesystem (Linux) or sync client (cross-platform).
// NO davfs2, NO rclone, NO net use, NO mount_webdav.
type MountManager struct {
	mu      sync.RWMutex
	targets map[string]*MountTarget
	server  *FileServer   // local server (runs on this Nexus)
	closers []interface{} // active mount handles (for cleanup)
}

// NewMountManager creates a mount manager.
// localBackend is the backend for the Nexus node itself (optional).
func NewMountManager(localBackend Backend) *MountManager {
	mm := &MountManager{
		targets: make(map[string]*MountTarget),
	}
	if localBackend != nil {
		fs := NewFileServer(localBackend, 0, "")
		mm.server = fs
	}
	return mm
}

// StartLocalServer starts the local file server on an available port.
func (mm *MountManager) StartLocalServer() (int, error) {
	if mm.server == nil {
		return 0, fmt.Errorf("no local backend configured")
	}
	return mm.server.Start()
}

// StopLocalServer stops the local file server.
func (mm *MountManager) StopLocalServer() {
	if mm.server != nil {
		mm.server.Stop()
	}
}

// LocalURL returns the URL of the local file server.
func (mm *MountManager) LocalURL() string {
	if mm.server != nil {
		return mm.server.URL()
	}
	return ""
}

// CreateMount starts a FileServer on a backend and mounts it locally
// using our own FUSE filesystem (Linux) or sync client (cross-platform).
func (mm *MountManager) CreateMount(id string, driver protocol.StorageDriver, backend Backend, mountPoint, remoteDir string) (*MountTarget, error) {
	authToken := fmt.Sprintf("mount-%s-%d", id, time.Now().UnixNano())

	fs := NewFileServer(backend, 0, authToken)
	port, err := fs.Start()
	if err != nil {
		return nil, fmt.Errorf("start fileserver: %w", err)
	}

	target := &MountTarget{
		ID:         id,
		Driver:     driver,
		RemoteDir:  remoteDir,
		MountPath:  mountPoint,
		FileServer: fs,
		Port:       port,
		AuthToken:  authToken,
		Status:     "mounting",
		CreatedAt:  time.Now(),
	}

	// Mount using our own filesystem
	closer, err := MountLocal(backend, mountPoint, fs.URL())
	if err != nil {
		fs.Stop()
		return nil, fmt.Errorf("mount local: %w", err)
	}

	mm.mu.Lock()
	mm.targets[id] = target
	mm.closers = append(mm.closers, closer)
	mm.mu.Unlock()

	target.Status = "mounted"
	log.Printf("[Mount] ✅ %s mounted at %s (port=%d, driver=%s)",
		id, mountPoint, port, driver)
	return target, nil
}

// DestroyMount stops a file server and unmounts.
func (mm *MountManager) DestroyMount(id string) error {
	mm.mu.Lock()
	target := mm.targets[id]
	delete(mm.targets, id)
	mm.mu.Unlock()

	if target == nil {
		return fmt.Errorf("mount %s not found", id)
	}

	// Unmount using our own system
	if target.MountPath != "" {
		if err := UnmountLocal(target); err != nil {
			return err
		}
	}

	if target.FileServer != nil {
		target.FileServer.Stop()
	}

	log.Printf("[Mount] Destroyed mount %s", id)
	return nil
}

// ListMounts returns all active mount targets.
func (mm *MountManager) ListMounts() []*MountTarget {
	mm.mu.RLock()
	defer mm.mu.RUnlock()
	out := make([]*MountTarget, 0, len(mm.targets))
	for _, t := range mm.targets {
		cp := *t
		out = append(out, &cp)
	}
	return out
}

// Cleanup unmounts and stops all mounts. Call on shutdown.
func (mm *MountManager) Cleanup() {
	mm.mu.Lock()
	defer mm.mu.Unlock()

	for id := range mm.targets {
		if t, ok := mm.targets[id]; ok {
			if t.FileServer != nil {
				t.FileServer.Stop()
			}
		}
	}

	for _, c := range mm.closers {
		if err := UnmountLocal(c); err != nil {
			log.Printf("[Mount] cleanup unmount failed for %T: %v", c, err)
		}
	}

	mm.targets = make(map[string]*MountTarget)
	mm.closers = nil
	log.Println("[Mount] All mounts cleaned up")
}

// ── OS Mount Integration ──
// Uses our OWN FUSE filesystem (Linux) or sync client (cross-platform).
// NO davfs2, NO rclone, NO net use, NO mount_webdav.

// MountToOS mounts the VPS mesh as a local directory using our own implementation.
// On Linux: FUSE via go-fuse (our custom VPSFS filesystem)
// On Windows/macOS: VPSSyncClient (keeps a local folder in sync)
func MountToOS(backend Backend, mountPoint string, serverURL ...string) (interface{}, error) {
	if err := os.MkdirAll(mountPoint, 0755); err != nil {
		return nil, fmt.Errorf("create mount point: %w", err)
	}
	url := ""
	if len(serverURL) > 0 {
		url = serverURL[0]
	}
	return MountLocal(backend, mountPoint, url)
}

// ── NodeStorageManager ──
// Auto-discovers remote storage on each VPS node and merges them into
// ONE unified namespace (MultiBackend). When a sentry connects and advertises
// its WebDAV server, Nexus adds it here. When a node disconnects, Nexus removes it.
// This is how 10 separate VPS SSDs become "one computer's filesystem."

type NodeStorageManager struct {
	mu      sync.RWMutex
	nodes   map[string]*nodeStorage // nodeID → storage info
	unified *MultiBackend           // aggregated namespace
}

type nodeStorage struct {
	NodeID  string
	BaseURL string // e.g. "http://10.0.0.1:8081"
	Backend *HTTPBackend
}

// NewNodeStorageManager creates a manager for distributed node storage.
func NewNodeStorageManager() *NodeStorageManager {
	return &NodeStorageManager{
		nodes:   make(map[string]*nodeStorage),
		unified: NewMultiBackend(nil, nil),
	}
}

// AddNode adds a node's storage to the unified namespace.
// baseURL is the HTTP URL of the node's storage server (e.g., "http://10.0.0.1:8081").
func (nsm *NodeStorageManager) AddNode(nodeID, baseURL string) {
	nsm.mu.Lock()
	defer nsm.mu.Unlock()

	// Remove old backend if node re-registers
	if old, ok := nsm.nodes[nodeID]; ok {
		nsm.unified.RemoveBackend(nodeID)
		old.Backend.Close()
	}

	backend := NewHTTPBackend(baseURL)
	nsm.nodes[nodeID] = &nodeStorage{
		NodeID:  nodeID,
		BaseURL: baseURL,
		Backend: backend,
	}

	// Add to unified namespace (wrapped in CachedBackend for performance)
	cached := NewCachedBackend(backend)
	nsm.unified.AddBackend(cached, nodeID)

	log.Printf("[Storage] Merged node %s into unified namespace (url=%s)", nodeID, baseURL)
}

// RemoveNode removes a node's storage from the unified namespace.
func (nsm *NodeStorageManager) RemoveNode(nodeID string) {
	nsm.mu.Lock()
	defer nsm.mu.Unlock()

	if old, ok := nsm.nodes[nodeID]; ok {
		nsm.unified.RemoveBackend(nodeID)
		old.Backend.Close()
		delete(nsm.nodes, nodeID)
		log.Printf("[Storage] Removed node %s from unified namespace", nodeID)
	}
}

// Unified returns the aggregated MultiBackend containing all nodes' storage.
func (nsm *NodeStorageManager) Unified() *MultiBackend {
	return nsm.unified
}

// ListNodeStorage returns all registered node storage endpoints.
func (nsm *NodeStorageManager) ListNodeStorage() []nodeStorage {
	nsm.mu.RLock()
	defer nsm.mu.RUnlock()
	out := make([]nodeStorage, 0, len(nsm.nodes))
	for _, ns := range nsm.nodes {
		out = append(out, *ns)
	}
	return out
}
