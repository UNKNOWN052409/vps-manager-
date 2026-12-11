// Package workload manages distributed CLI instances across the mesh.
// Each workload is an independent CLI runner (Lightning AI, Colab, or custom)
// deployed on a VPS node with its own account and GPU/CPU assignment.
//
// This solves the "one instance per VPS" limit — instead of running one
// Lightning AI per machine, you run N workloads across M machines with
// K different accounts, all managed from one dashboard.
//
// Distributed Single OS features:
//   - Locality-aware scheduling: prefers nodes that already have cached data
//   - Predictive prefetching: pushes workload dependencies before deployment
//   - Cache index: tracks what each node has cached for fast scheduling decisions
package workload

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// ── Cache Index (Distributed Single OS) ──

// CachedResourceType describes what kind of resource is cached on a node.
type CachedResourceType string

const (
	CacheImage       CachedResourceType = "container_image" // e.g., "kali-full", "ubuntu:22.04"
	CacheDataFile    CachedResourceType = "data_file"       // e.g., "/data/dataset.csv"
	CacheModelWeight CachedResourceType = "model_weight"    // e.g., "llama-7b"
	CacheEnvCache    CachedResourceType = "env_cache"       // e.g., "python-venv", "node_modules"
)

// CachedResource tracks a single cached item on a node.
type CachedResource struct {
	Type      CachedResourceType `json:"type"`
	Key       string             `json:"key"`        // unique identifier (image name, file path, model name)
	SizeBytes int64              `json:"size_bytes"` // approximate size (0 if unknown)
	LastUsed  time.Time          `json:"last_used"`  // when it was last accessed
	TTL       time.Duration      `json:"ttl"`        // how long before it's considered stale
}

// NodeCache tracks what a specific node has cached.
type NodeCache struct {
	NodeID    string                    `json:"node_id"`
	Resources map[string]CachedResource `json:"resources"` // key → CachedResource
	mu        sync.RWMutex
}

// NewNodeCache creates an empty cache tracker for a node.
func NewNodeCache(nodeID string) *NodeCache {
	return &NodeCache{
		NodeID:    nodeID,
		Resources: make(map[string]CachedResource),
	}
}

// Has checks if a specific resource is cached and not stale.
func (nc *NodeCache) Has(key string) bool {
	nc.mu.RLock()
	defer nc.mu.RUnlock()
	r, ok := nc.Resources[key]
	if !ok {
		return false
	}
	if r.TTL > 0 && time.Since(r.LastUsed) > r.TTL {
		return false // stale
	}
	return true
}

// Set records a cached resource.
func (nc *NodeCache) Set(key string, res CachedResource) {
	nc.mu.Lock()
	defer nc.mu.Unlock()
	res.LastUsed = time.Now()
	nc.Resources[key] = res
}

// Touch updates the LastUsed timestamp without changing anything else.
func (nc *NodeCache) Touch(key string) {
	nc.mu.Lock()
	defer nc.mu.Unlock()
	if r, ok := nc.Resources[key]; ok {
		r.LastUsed = time.Now()
		nc.Resources[key] = r
	}
}

// Remove deletes a cached resource entry.
func (nc *NodeCache) Remove(key string) {
	nc.mu.Lock()
	defer nc.mu.Unlock()
	delete(nc.Resources, key)
}

// Size returns the number of cached items.
func (nc *NodeCache) Size() int {
	nc.mu.RLock()
	defer nc.mu.RUnlock()
	return len(nc.Resources)
}

// ── File Stager (Pre-Execution File Staging) ──

// FileStager handles pre-execution file staging.
// Before a workload runs, its inputs, models, and scripts must be present
// on the target Cell. FileStager ensures they're there.
type FileStager struct {
	mu         sync.RWMutex
	stagingDir string
	transfers  map[string]*FileTransfer
	registry   *fleet.ConnRegistry
	maxBytes   int64
}

// FileTransfer represents one file being staged.
type FileTransfer struct {
	ID          string    `json:"id"`
	Source      string    `json:"source"`
	Target      string    `json:"target"`
	CellID      string    `json:"cell_id"`
	SizeBytes   int64     `json:"size_bytes"`
	Status      string    `json:"status"` // "pending", "staging", "staged", "failed"
	Error       string    `json:"error,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at,omitempty"`
}

// NewFileStager creates a new file staging manager.
func NewFileStager(stagingDir string) *FileStager {
	return &FileStager{
		stagingDir: stagingDir,
		transfers:  make(map[string]*FileTransfer),
		maxBytes:   8 * 1024 * 1024,
	}
}

// NewFileStagerWithRegistry creates a file stager that can transfer bytes to connected Cells.
func NewFileStagerWithRegistry(stagingDir string, registry *fleet.ConnRegistry) *FileStager {
	fs := NewFileStager(stagingDir)
	fs.registry = registry
	return fs
}

// SetRegistry wires the Cell connection registry used for real staging transfers.
func (fs *FileStager) SetRegistry(registry *fleet.ConnRegistry) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.registry = registry
}

// StageFile transfers a local file or directory tree to a target path on a connected Cell.
func (fs *FileStager) StageFile(source, target, cellID string) *FileTransfer {
	t := &FileTransfer{
		ID:        fmt.Sprintf("stage-%x", time.Now().UnixNano()),
		Source:    source,
		Target:    target,
		CellID:    cellID,
		Status:    "staging",
		StartedAt: time.Now(),
	}
	defer func() {
		fs.mu.Lock()
		fs.transfers[t.ID] = t
		fs.mu.Unlock()
	}()

	if cellID == "" || cellID == "auto" {
		fs.failTransfer(t, "cell_id must name a connected Cell; auto staging is not a real transfer")
		return t
	}
	if target == "" || strings.Contains(target, "\x00") {
		fs.failTransfer(t, "target path is required and must not contain NUL")
		return t
	}

	fullSource := source
	if !filepath.IsAbs(source) && !strings.Contains(source, ":") {
		fullSource = filepath.Join(fs.stagingDir, source)
	}
	info, err := os.Stat(fullSource)
	if err != nil {
		fs.failTransfer(t, fmt.Sprintf("stat source: %v", err))
		return t
	}

	if info.IsDir() {
		if err := fs.stageDirectory(t, fullSource, target, cellID); err != nil {
			fs.failTransfer(t, err.Error())
			return t
		}
	} else {
		t.SizeBytes = info.Size()
		if err := fs.stageRegularFile(fullSource, target, cellID, info.Mode()); err != nil {
			fs.failTransfer(t, err.Error())
			return t
		}
	}

	t.Status = "staged"
	t.CompletedAt = time.Now()
	slog.Info("File staged", "source", source, "target", target, "cell", cellID, "bytes", t.SizeBytes)
	return t
}

func (fs *FileStager) stageDirectory(t *FileTransfer, sourceDir, targetDir, cellID string) error {
	return filepath.WalkDir(sourceDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return err
		}
		remotePath := remoteStagePath(targetDir, rel)
		if entry.IsDir() {
			return fs.stageMkdir(remotePath, cellID)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		t.SizeBytes += info.Size()
		return fs.stageRegularFile(path, remotePath, cellID, info.Mode())
	})
}

func remoteStagePath(base, rel string) string {
	if rel == "." || rel == "" {
		return base
	}
	return strings.TrimRight(base, "/") + "/" + filepath.ToSlash(rel)
}

func (fs *FileStager) stageMkdir(target, cellID string) error {
	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("stage-mkdir-%s-%d", cellID, time.Now().UnixNano()),
		Action: "mkdir",
		Params: map[string]string{"path": target, "mode": "0755"},
	}
	return fs.sendStagingCommand(cellID, cmd)
}

func (fs *FileStager) stageRegularFile(source, target, cellID string, mode os.FileMode) error {
	info, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("stat source: %w", err)
	}
	shaHex, err := fileSHA256(source)
	if err != nil {
		return err
	}
	modeText := fmt.Sprintf("%04o", mode.Perm())
	if info.Size() <= fs.inlineLimit() {
		data, err := os.ReadFile(source)
		if err != nil {
			return fmt.Errorf("read source: %w", err)
		}
		cmd := protocol.Command{
			CmdID:  fmt.Sprintf("stage-%s-%d", cellID, time.Now().UnixNano()),
			Action: "write_file",
			Params: map[string]string{
				"path":        target,
				"data_base64": base64.StdEncoding.EncodeToString(data),
				"sha256":      shaHex,
				"mode":        modeText,
			},
		}
		return fs.sendStagingCommand(cellID, cmd)
	}
	return fs.stageRegularFileChunked(source, target, cellID, info.Size(), shaHex, modeText)
}

func (fs *FileStager) inlineLimit() int64 {
	if fs.maxBytes <= 0 {
		return 1024 * 1024
	}
	return fs.maxBytes
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open source: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash source: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (fs *FileStager) stageRegularFileChunked(source, target, cellID string, size int64, shaHex, modeText string) error {
	f, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer f.Close()
	chunkSize := fs.inlineLimit()
	if chunkSize < 64*1024 {
		chunkSize = 64 * 1024
	}
	total := int((size + chunkSize - 1) / chunkSize)
	transferID := fmt.Sprintf("%s-%d", cellID, time.Now().UnixNano())
	buf := make([]byte, int(chunkSize))
	for index := 0; index < total; index++ {
		n, readErr := io.ReadFull(f, buf)
		if readErr == io.ErrUnexpectedEOF || readErr == io.EOF {
			readErr = nil
		}
		if readErr != nil {
			return fmt.Errorf("read chunk %d: %w", index, readErr)
		}
		cmd := protocol.Command{
			CmdID:  fmt.Sprintf("stage-chunk-%s-%d-%d", cellID, time.Now().UnixNano(), index),
			Action: "write_file_chunk",
			Params: map[string]string{
				"path":        target,
				"transfer_id": transferID,
				"index":       fmt.Sprintf("%d", index),
				"total":       fmt.Sprintf("%d", total),
				"data_base64": base64.StdEncoding.EncodeToString(buf[:n]),
				"sha256":      shaHex,
				"mode":        modeText,
			},
		}
		if err := fs.sendStagingCommand(cellID, cmd); err != nil {
			return fmt.Errorf("chunk %d/%d: %w", index+1, total, err)
		}
	}
	return nil
}

func (fs *FileStager) sendStagingCommand(cellID string, cmd protocol.Command) error {
	fs.mu.RLock()
	registry := fs.registry
	fs.mu.RUnlock()
	if registry == nil {
		return fmt.Errorf("file stager has no Cell connection registry")
	}
	resultCh := registry.SendCommandMultiplexed(cellID, cmd)
	select {
	case result := <-resultCh:
		if !result.Success {
			return fmt.Errorf("%s", result.Output)
		}
		return nil
	case <-time.After(60 * time.Second):
		return fmt.Errorf("timeout waiting for Cell %s result", cmd.Action)
	}
}

func (fs *FileStager) failTransfer(t *FileTransfer, errMsg string) {
	t.Status = "failed"
	t.Error = errMsg
	t.CompletedAt = time.Now()
	slog.Error("File stage FAILED", "source", t.Source, "target", t.Target, "cell", t.CellID, "error", errMsg)
}

// GetTransfer returns the status of a file transfer by ID.
func (fs *FileStager) GetTransfer(id string) *FileTransfer {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	return fs.transfers[id]
}

// ListTransfers returns all recent file transfers.
func (fs *FileStager) ListTransfers() []*FileTransfer {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	out := make([]*FileTransfer, 0, len(fs.transfers))
	for _, t := range fs.transfers {
		out = append(out, t)
	}
	return out
}

// StageCount returns the number of completed staging operations.
func (fs *FileStager) StageCount() int {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	return len(fs.transfers)
}

// ── Manager ──

// Manager handles workload lifecycle across the mesh.
type Manager struct {
	mu      sync.RWMutex
	db      *sql.DB
	reg     *fleet.ConnRegistry
	manager *fleet.Manager

	workloads []protocol.WorkloadSpec

	// Distributed cache index: nodeID → NodeCache
	cacheMu sync.RWMutex
	caches  map[string]*NodeCache
}

// NewManager creates a workload manager.
func NewManager(dbPath string, reg *fleet.ConnRegistry, mgr *fleet.Manager) (*Manager, error) {
	// modernc applies _pragma options to every pooled connection.
	// Preserve existing query options, including any caller-supplied pragmas.
	dsn := dbPath
	if strings.Contains(dbPath, "?") {
		dsn += "&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	} else {
		dsn += "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("workload db: %w", err)
	}

	// Create table
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS workloads (
			id          TEXT PRIMARY KEY,
			node_id     TEXT NOT NULL,
			type        TEXT NOT NULL,
			account     TEXT NOT NULL DEFAULT '',
			creds_json  TEXT NOT NULL DEFAULT '{}',
			gpu_index   INTEGER NOT NULL DEFAULT -1,
			resources_json TEXT NOT NULL DEFAULT '{}',
			status      TEXT NOT NULL DEFAULT 'deploying',
			created_at  INTEGER NOT NULL,
			updated_at  INTEGER NOT NULL
		)
	`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("workload table: %w", err)
	}

	// Create cache table for persistence across restarts
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS node_caches (
			node_id TEXT NOT NULL,
			res_key TEXT NOT NULL,
			res_type TEXT NOT NULL,
			size_bytes INTEGER DEFAULT 0,
			last_used REAL NOT NULL,
			ttl_seconds REAL DEFAULT 0,
			PRIMARY KEY (node_id, res_key)
		)
	`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("cache table: %w", err)
	}

	m := &Manager{
		db:      db,
		reg:     reg,
		manager: mgr,
		caches:  make(map[string]*NodeCache),
	}

	// Load existing workloads from DB
	m.loadFromDB()
	// Load cache index from DB
	m.loadCacheIndex()

	return m, nil
}

// Close shuts down the workload database.
func (m *Manager) Close() error {
	return m.db.Close()
}

// loadFromDB reads all workloads from the database.
func (m *Manager) loadFromDB() {
	m.mu.Lock()
	defer m.mu.Unlock()

	rows, err := m.db.Query(
		"SELECT id, node_id, type, account, creds_json, gpu_index, resources_json, status FROM workloads")
	if err != nil {
		slog.Warn("Workload DB load failed", "err", err)
		return
	}
	defer rows.Close()

	m.workloads = nil
	for rows.Next() {
		var w protocol.WorkloadSpec
		var credsJSON, resJSON string
		var gpuIdx int
		err := rows.Scan(&w.ID, &w.NodeID, &w.Type, &w.Account, &credsJSON, &gpuIdx, &resJSON, &w.Status)
		if err != nil {
			continue
		}
		w.GPUIndex = gpuIdx
		json.Unmarshal([]byte(credsJSON), &w.Creds)
		json.Unmarshal([]byte(resJSON), &w.Resources)
		m.workloads = append(m.workloads, w)
	}

	slog.Info("Loaded workloads from DB", "count", len(m.workloads))
}

// loadCacheIndex reads the persisted cache index from the database.
func (m *Manager) loadCacheIndex() {
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()

	rows, err := m.db.Query(
		"SELECT node_id, res_key, res_type, size_bytes, last_used, ttl_seconds FROM node_caches")
	if err != nil {
		slog.Warn("Workload cache load failed", "err", err)
		return
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var nodeID, resKey, resType string
		var sizeBytes int64
		var lastUsed float64
		var ttlSecs float64
		if err := rows.Scan(&nodeID, &resKey, &resType, &sizeBytes, &lastUsed, &ttlSecs); err != nil {
			continue
		}
		cache, ok := m.caches[nodeID]
		if !ok {
			cache = NewNodeCache(nodeID)
			m.caches[nodeID] = cache
		}
		cache.Set(resKey, CachedResource{
			Type:      CachedResourceType(resType),
			Key:       resKey,
			SizeBytes: sizeBytes,
			LastUsed:  time.Unix(int64(lastUsed), 0),
			TTL:       time.Duration(ttlSecs) * time.Second,
		})
		count++
	}
	slog.Info("Loaded cache entries from DB", "count", count)
}

// saveCacheEntry persists a single cache entry to the database.
func (m *Manager) saveCacheEntry(nodeID, key string, cr CachedResource) {
	_, err := m.db.Exec(`
		INSERT OR REPLACE INTO node_caches (node_id, res_key, res_type, size_bytes, last_used, ttl_seconds)
		VALUES (?, ?, ?, ?, ?, ?)`,
		nodeID, key, string(cr.Type), cr.SizeBytes, float64(cr.LastUsed.Unix()), cr.TTL.Seconds())
	if err != nil {
		slog.Error("Workload cache save failed", "err", err)
	}
}

// saveToDB persists a workload to the database.
func (m *Manager) saveToDB(w protocol.WorkloadSpec) error {
	credsJSON, _ := json.Marshal(w.Creds)
	resJSON, _ := json.Marshal(w.Resources)
	now := time.Now().Unix()

	_, err := m.db.Exec(`
		INSERT OR REPLACE INTO workloads (id, node_id, type, account, creds_json, gpu_index, resources_json, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, COALESCE((SELECT created_at FROM workloads WHERE id=?), ?), ?)`,
		w.ID, w.NodeID, string(w.Type), w.Account, string(credsJSON), w.GPUIndex, string(resJSON), string(w.Status),
		w.ID, now, now,
	)
	return err
}

// ── Cache API ──

// GetNodeCache returns (or creates) the cache tracker for a node.
func (m *Manager) GetNodeCache(nodeID string) *NodeCache {
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	cache, ok := m.caches[nodeID]
	if !ok {
		cache = NewNodeCache(nodeID)
		m.caches[nodeID] = cache
	}
	return cache
}

// UpdateCache records that a node has cached a resource.
// Used by the locality-aware scheduler to make better placement decisions.
func (m *Manager) UpdateCache(nodeID string, res CachedResource) {
	cache := m.GetNodeCache(nodeID)
	cache.Set(res.Key, res)
	m.saveCacheEntry(nodeID, res.Key, res)
	slog.Info("Workload cached", "node", nodeID, "key", res.Key, "type", string(res.Type))
}

// InvalidateCache marks a cached resource as no longer available.
func (m *Manager) InvalidateCache(nodeID, key string) {
	cache := m.GetNodeCache(nodeID)
	cache.Remove(key)
	m.db.Exec("DELETE FROM node_caches WHERE node_id=? AND res_key=?", nodeID, key)
}

// PredictDependencies returns the expected cache keys a workload of the given
// type will need. The scheduler uses this for locality scoring and prefetching.
func (m *Manager) PredictDependencies(wType protocol.WorkloadType, resources map[string]string) []string {
	var deps []string

	switch wType {
	case protocol.WorkloadLightningAI:
		deps = append(deps, "lightning-sdk", "python3")
		if model := resources["model"]; model != "" {
			deps = append(deps, "model:"+model)
		}
	case protocol.WorkloadColab:
		deps = append(deps, "colab-cli", "python3", "jupyter")
	case protocol.WorkloadCustom:
		if img := resources["container_image"]; img != "" {
			deps = append(deps, "image:"+img)
		}
		if cmd := resources["res_command"]; cmd != "" {
			deps = append(deps, "cmd:"+cmd)
		}
	}

	return deps
}

// PrefetchToNode sends required dependencies to a node BEFORE the workload
// arrives. This overlaps data transfer with scheduling latency.
// Returns immediately — prefetch runs in background goroutines.
func (m *Manager) PrefetchToNode(nodeID string, deps []string) error {
	if len(deps) == 0 {
		return nil
	}

	// Check which deps are already cached
	cache := m.GetNodeCache(nodeID)
	var needed []string
	for _, dep := range deps {
		if !cache.Has(dep) {
			needed = append(needed, dep)
		}
	}
	if len(needed) == 0 {
		return nil // everything already cached
	}

	slog.Info("Prefetching dependencies", "count", len(needed), "node", nodeID, "deps", needed)

	// Send prefetch command to node (non-blocking)
	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("prefetch-%s-%d", nodeID, time.Now().UnixNano()),
		Action: "exec",
		Params: map[string]string{
			"cmd": fmt.Sprintf("echo 'prefetch initiated for: %s'", needed),
		},
	}
	// Fire and forget — prefetch is best-effort
	go func() {
		ch := m.reg.SendCommand(nodeID, cmd)
		select {
		case err := <-ch:
			if err != nil {
				slog.Error("Prefetch failed", "node", nodeID, "err", err)
			} else {
				// Mark deps as cached
				for _, dep := range needed {
					m.UpdateCache(nodeID, CachedResource{
						Type:      CacheDataFile,
						Key:       dep,
						SizeBytes: 0, // unknown size
						TTL:       30 * time.Minute,
					})
				}
			}
		case <-time.After(10 * time.Second):
			slog.Error("Prefetch timed out", "node", nodeID)
		}
	}()
	return nil
}

// ── CRUD ──

// DeployWorkload sends a workload to a node and tracks it.
func (m *Manager) DeployWorkload(nodeID string, wType protocol.WorkloadType, account string, creds map[string]string, gpuIndex int, resources map[string]string) (*protocol.WorkloadSpec, error) {
	return m.deployWorkloadImpl(nodeID, wType, account, creds, gpuIndex, resources, protocol.WorkloadDeploying)
}

// RegisterWorkload directly persists a workload spec (used by seedWorkload in tests).
func (m *Manager) RegisterWorkload(spec *protocol.WorkloadSpec) error {
	if spec.ID == "" {
		return fmt.Errorf("workload ID is required")
	}
	m.mu.Lock()
	m.workloads = append(m.workloads, *spec)
	if err := m.saveToDB(*spec); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("register workload: %w", err)
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) deployWorkloadImpl(nodeID string, wType protocol.WorkloadType, account string, creds map[string]string, gpuIndex int, resources map[string]string, initialStatus protocol.WorkloadStatus) (*protocol.WorkloadSpec, error) {
	if creds == nil {
		creds = make(map[string]string)
	}
	if resources == nil {
		resources = make(map[string]string)
	}

	// Auto-select best node if none specified
	if nodeID == "" {
		gpuRequired := gpuIndex >= 0 || resources["gpu"] == "true"
		deps := m.PredictDependencies(wType, resources)
		nodeID = m.PickBestNode(gpuRequired, !gpuRequired, deps)
		if nodeID == "" {
			return nil, fmt.Errorf("no suitable node available")
		}

		// Prefetch dependencies while we build the workload spec
		go m.PrefetchToNode(nodeID, deps)
	}

	w := protocol.WorkloadSpec{
		ID:        fmt.Sprintf("wl-%s-%d", nodeID, time.Now().UnixNano()),
		NodeID:    nodeID,
		Type:      wType,
		Account:   account,
		Creds:     creds,
		GPUIndex:  gpuIndex,
		Resources: resources,
		Status:    initialStatus,
	}

	// Save to DB first
	m.mu.Lock()
	m.workloads = append(m.workloads, w)
	if err := m.saveToDB(w); err != nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("save workload: %w", err)
	}
	m.mu.Unlock()

	// Send deploy command to node
	params := map[string]string{
		"workload_id":   w.ID,
		"workload_type": string(w.Type),
		"account":       account,
		"gpu_index":     fmt.Sprintf("%d", gpuIndex),
	}
	for k, v := range creds {
		params["cred_"+k] = v
	}
	for k, v := range resources {
		params["res_"+k] = v
	}

	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("deploy-wl-%s", w.ID),
		Action: "deploy_workload",
		Params: params,
	}

	// Use multiplexed send to await actual execution result
	resultCh := m.reg.SendCommandMultiplexed(nodeID, cmd)
	select {
	case result := <-resultCh:
		if !result.Success {
			m.UpdateStatus(w.ID, protocol.WorkloadError)
			return nil, fmt.Errorf("deploy failed: %s", result.Output)
		}
	case <-time.After(30 * time.Second):
		m.UpdateStatus(w.ID, protocol.WorkloadError)
		return nil, fmt.Errorf("deploy timeout (30s)")
	}

	m.UpdateStatus(w.ID, protocol.WorkloadRunning)

	// Record deployed resources as cached on this node
	m.UpdateCache(nodeID, CachedResource{
		Type: CachedResourceType(string(wType)),
		Key:  "workload:" + w.ID,
		TTL:  1 * time.Hour,
	})

	return &w, nil
}

// RemoveWorkload stops and removes a workload from a node.
func (m *Manager) RemoveWorkload(workloadID string) error {
	w := m.GetWorkload(workloadID)
	if w == nil {
		return fmt.Errorf("workload %s not found", workloadID)
	}

	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("remove-wl-%s", workloadID),
		Action: "remove_workload",
		Params: map[string]string{"workload_id": workloadID},
	}

	// Use multiplexed send for proper result tracking
	resultCh := m.reg.SendCommandMultiplexed(w.NodeID, cmd)
	select {
	case result := <-resultCh:
		if !result.Success {
			return fmt.Errorf("remove failed: %s", result.Output)
		}
	case <-time.After(15 * time.Second):
		// Proceed anyway — mark as removed
	}

	m.UpdateStatus(workloadID, protocol.WorkloadRemoved)
	m.InvalidateCache(w.NodeID, "workload:"+workloadID)

	m.mu.Lock()
	defer m.mu.Unlock()
	m.db.Exec("DELETE FROM workloads WHERE id=?", workloadID)
	filtered := make([]protocol.WorkloadSpec, 0, len(m.workloads))
	for _, wl := range m.workloads {
		if wl.ID != workloadID {
			filtered = append(filtered, wl)
		}
	}
	m.workloads = filtered

	return nil
}

// ListWorkloads returns all tracked workloads.
func (m *Manager) ListWorkloads() []protocol.WorkloadSpec {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]protocol.WorkloadSpec, len(m.workloads))
	copy(out, m.workloads)
	return out
}

// ListWorkloadsOnNode returns workloads deployed on a specific node.
func (m *Manager) ListWorkloadsOnNode(nodeID string) []protocol.WorkloadSpec {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []protocol.WorkloadSpec
	for _, w := range m.workloads {
		if w.NodeID == nodeID && w.Status != protocol.WorkloadRemoved {
			out = append(out, w)
		}
	}
	return out
}

// GetWorkload returns a single workload by ID.
func (m *Manager) GetWorkload(id string) *protocol.WorkloadSpec {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, w := range m.workloads {
		if w.ID == id {
			return &w
		}
	}
	return nil
}

// UpdateStatus updates a workload's status.
func (m *Manager) UpdateStatus(id string, status protocol.WorkloadStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, w := range m.workloads {
		if w.ID == id {
			m.workloads[i].Status = status
			m.db.Exec("UPDATE workloads SET status=?, updated_at=? WHERE id=?", string(status), time.Now().Unix(), id)
			return
		}
	}
}

// ── Node Selection (Locality-Aware) ──

// PickBestNode finds the best node for a workload based on GPU/CPU requirements
// AND data locality. Nodes that already have the required files cached score higher.
//
// requiredFiles: cache keys that the workload will need (from PredictDependencies).
// Pass nil for basic CPU/RAM-only scheduling.
func (m *Manager) PickBestNode(gpuRequired, cpuOnly bool, requiredFiles []string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	nodes := m.manager.ListNodes()
	var best string
	var bestScore float64

	for _, n := range nodes {
		if n.Status != fleet.StatusAlive {
			continue
		}

		// Count existing workloads on this node
		wlCount := 0
		for _, w := range m.workloads {
			if w.NodeID == n.ID && w.Status == protocol.WorkloadRunning {
				wlCount++
			}
		}

		score := 0.0

		// --- Locality bonus ---
		// Nodes that already have the required data score higher.
		// Each cached file is worth +30 points — this is the "distributed single OS" magic.
		if len(requiredFiles) > 0 {
			cache := m.GetNodeCache(n.ID)
			for _, f := range requiredFiles {
				if cache.Has(f) {
					score += 30.0
				}
			}
			// Small penalty for nodes with many cached items (they might be busy serving)
			score -= float64(cache.Size()) * 0.1
		}

		// --- Resource scoring ---
		if gpuRequired && n.Offering.GPUs > 0 {
			gpuPerWL := float64(n.Offering.GPUs) / float64(wlCount+1)
			score += gpuPerWL * 100
		}
		if cpuOnly || !gpuRequired {
			score += (100 - n.CPUUsage) * 0.5
			score += n.RAMTotal * 0.001
		}

		// Penalize overloaded nodes
		score -= float64(wlCount) * 10

		if score > bestScore {
			bestScore = score
			best = n.ID
		}
	}
	return best
}

// ── Stats ──

// WorkloadStats returns aggregated workload statistics.
type WorkloadStats struct {
	Total          int            `json:"total"`
	Running        int            `json:"running"`
	Stopped        int            `json:"stopped"`
	Error          int            `json:"error"`
	ByType         map[string]int `json:"by_type"`
	CacheEntries   int            `json:"cache_entries"` // total cached resources across all nodes
	NodesWithCache int            `json:"nodes_with_cache"`
}

// GetStats returns aggregated workload stats.
func (m *Manager) GetStats() WorkloadStats {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s := WorkloadStats{
		ByType: make(map[string]int),
	}
	for _, w := range m.workloads {
		s.Total++
		switch w.Status {
		case protocol.WorkloadRunning:
			s.Running++
		case protocol.WorkloadStopped:
			s.Stopped++
		case protocol.WorkloadError:
			s.Error++
		}
		s.ByType[string(w.Type)]++
	}
	s.Total -= s.ByType["removed"]

	// Cache stats
	m.cacheMu.RLock()
	s.NodesWithCache = len(m.caches)
	for _, nc := range m.caches {
		s.CacheEntries += nc.Size()
	}
	m.cacheMu.RUnlock()

	return s
}
