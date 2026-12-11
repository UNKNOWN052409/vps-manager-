package mount

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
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
	slog.Info("Mount successful", "id", id, "mount_point", mountPoint, "port", port, "driver", driver)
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

	slog.Info("Mount destroyed", "id", id)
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
			slog.Error("Mount cleanup unmount failed", "type", c, "err", err)
		}
	}

	mm.targets = make(map[string]*MountTarget)
	mm.closers = nil
	slog.Info("All mounts cleaned up")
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
// its HTTPS storage server, Nexus probes its trusted configured endpoint first.
// This is how 10 separate VPS SSDs become "one computer's filesystem."

type NodeStorageManager struct {
	mu        sync.RWMutex
	nodes     map[string]*nodeStorage // nodeID → storage info
	unified   *MultiBackend           // aggregated namespace
	revisions map[string]uint64       // prevents an in-flight probe resurrecting a removed node
}

type nodeStorage struct {
	NodeID  string
	BaseURL string // operator-configured HTTPS origin
	Backend *HTTPBackend
}

// NewNodeStorageManager creates a manager for distributed node storage.
func NewNodeStorageManager() *NodeStorageManager {
	return &NodeStorageManager{
		nodes:     make(map[string]*nodeStorage),
		unified:   NewMultiBackend(nil, nil),
		revisions: make(map[string]uint64),
	}
}

// nodeStorageConfig is read exclusively from the operator-owned config file.
// Advertised tokens, roots, hosts and filesystem paths never populate it.
type nodeStorageConfig struct {
	BaseURL   string `json:"base_url"`
	TokenFile string `json:"token_file"`
	CAFile    string `json:"ca_file,omitempty"`
}

func readStorageConfigFile(filename string, limit int64) ([]byte, error) {
	f, err := os.Open(filename)
	if err != nil {
		return nil, fmt.Errorf("cannot open trusted storage configuration file")
	}
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("trusted storage configuration must be a regular file")
	}
	data, readErr := io.ReadAll(io.LimitReader(f, limit+1))
	closeErr := f.Close()
	if readErr != nil || closeErr != nil || int64(len(data)) > limit {
		return nil, fmt.Errorf("cannot read trusted storage configuration within size limit")
	}
	return data, nil
}

func trustedNodeStorage(nodeID string) (string, HTTPBackendOptions, error) {
	filename := os.Getenv("NEXUS_NODE_STORAGE_CONFIG")
	if filename == "" || !filepath.IsAbs(filename) {
		return "", HTTPBackendOptions{}, fmt.Errorf("NEXUS_NODE_STORAGE_CONFIG must name an absolute operator-owned JSON file")
	}
	data, err := readStorageConfigFile(filename, 1<<20)
	if err != nil {
		return "", HTTPBackendOptions{}, err
	}
	var config struct {
		Nodes map[string]nodeStorageConfig `json:"nodes"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil || len(config.Nodes) == 0 || len(config.Nodes) > 4096 {
		return "", HTTPBackendOptions{}, fmt.Errorf("invalid trusted node storage JSON configuration")
	}
	if err := decoder.Decode(new(interface{})); err != io.EOF {
		return "", HTTPBackendOptions{}, fmt.Errorf("trusted node storage configuration has trailing data")
	}
	node, ok := config.Nodes[nodeID]
	if !ok || nodeID == "" {
		return "", HTTPBackendOptions{}, fmt.Errorf("node has no trusted storage configuration")
	}
	endpoint, err := trustedStorageEndpoint(node.BaseURL)
	if err != nil {
		return "", HTTPBackendOptions{}, err
	}
	if node.TokenFile == "" {
		return "", HTTPBackendOptions{}, fmt.Errorf("trusted storage token_file is required")
	}
	resolve := func(name string) string {
		if filepath.IsAbs(name) {
			return name
		}
		return filepath.Join(filepath.Dir(filename), name)
	}
	token, err := readStorageConfigFile(resolve(node.TokenFile), 4098)
	if err != nil {
		return "", HTTPBackendOptions{}, err
	}
	options := HTTPBackendOptions{Token: strings.TrimSpace(string(token))}
	if !validStorageBearer(options.Token) {
		return "", HTTPBackendOptions{}, fmt.Errorf("invalid trusted storage bearer credential")
	}
	if node.CAFile != "" {
		pem, err := readStorageConfigFile(resolve(node.CAFile), 1<<20)
		if err != nil {
			return "", HTTPBackendOptions{}, err
		}
		options.RootCAs = x509.NewCertPool()
		if !options.RootCAs.AppendCertsFromPEM(pem) {
			return "", HTTPBackendOptions{}, fmt.Errorf("trusted storage ca_file contains no usable certificates")
		}
	}
	return endpoint.String(), options, nil
}

// AddAdvertisedNode accepts only a capability announcement. Every connection
// detail and secret is resolved from trusted configuration for authenticated nodeID.
func (nsm *NodeStorageManager) AddAdvertisedNode(ctx context.Context, nodeID string, announcement protocol.StorageMount) error {
	if nodeID == "" || announcement.Driver != protocol.StorageWebDAV ||
		announcement.Options["tls"] != "true" || announcement.Options["auth"] != "bearer" {
		return fmt.Errorf("storage announcement requires HTTPS and bearer authentication")
	}
	return nsm.AddNodeContext(ctx, nodeID, "")
}

// AddNode preserves existing direct callsites; an optional endpoint assertion must
// match operator configuration. No backend is published until its auth probe passes.
func (nsm *NodeStorageManager) AddNode(nodeID, baseURL string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return nsm.AddNodeContext(ctx, nodeID, baseURL)
}

func (nsm *NodeStorageManager) AddNodeContext(ctx context.Context, nodeID, baseURL string) error {
	nsm.mu.Lock()
	if nsm.revisions == nil {
		nsm.revisions = make(map[string]uint64)
	}
	nsm.revisions[nodeID]++
	revision := nsm.revisions[nodeID]
	nsm.mu.Unlock()

	trustedURL, options, err := trustedNodeStorage(nodeID)
	if err != nil {
		return err
	}
	if baseURL != "" {
		requested, err := trustedStorageEndpoint(baseURL)
		if err != nil || requested.String() != trustedURL {
			return fmt.Errorf("storage endpoint does not match trusted node configuration")
		}
	}
	backend := NewHTTPBackend(trustedURL, options)
	if err := backend.Probe(ctx); err != nil {
		_ = backend.Close()
		return fmt.Errorf("trusted storage HTTPS/authentication probe failed: %w", err)
	}

	nsm.mu.Lock()
	defer nsm.mu.Unlock()
	if err := ctx.Err(); err != nil {
		_ = backend.Close()
		return err
	}
	if nsm.revisions[nodeID] != revision {
		_ = backend.Close()
		return fmt.Errorf("storage registration superseded or node disconnected")
	}

	// Preserve an existing verified backend if the replacement probe fails.
	if old, ok := nsm.nodes[nodeID]; ok {
		nsm.unified.RemoveBackend(nodeID)
		_ = old.Backend.Close()
	}

	nsm.nodes[nodeID] = &nodeStorage{
		NodeID:  nodeID,
		BaseURL: trustedURL,
		Backend: backend,
	}

	// Add to unified namespace (wrapped in CachedBackend for performance)
	cached := NewCachedBackend(backend)
	nsm.unified.AddBackend(cached, nodeID)

	slog.Info("Storage verified and merged node into unified namespace", "node", nodeID, "url", trustedURL)
	return nil
}

// RemoveNode removes a node's storage from the unified namespace.
func (nsm *NodeStorageManager) RemoveNode(nodeID string) {
	nsm.mu.Lock()
	defer nsm.mu.Unlock()
	if nsm.revisions != nil {
		nsm.revisions[nodeID]++
	}

	if old, ok := nsm.nodes[nodeID]; ok {
		nsm.unified.RemoveBackend(nodeID)
		old.Backend.Close()
		delete(nsm.nodes, nodeID)
		slog.Info("Storage removed node from unified namespace", "node", nodeID)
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
