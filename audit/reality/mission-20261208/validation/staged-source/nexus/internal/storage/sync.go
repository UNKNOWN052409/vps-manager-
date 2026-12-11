// Package storage tracks circuit-scoped content registrations and sync candidates.
// It does not transfer bytes or acknowledge completed network replication.
package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	pathpkg "path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// ── File Manifest ──

// FileEntry tracks a single file in the mesh storage.
// Entries are keyed by circuit and content hash; registration is not a transfer ACK.
type FileEntry struct {
	Path       string    `json:"path"`        // original path on source node
	Hash       string    `json:"hash"`        // SHA-256 of content
	Size       uint64    `json:"size"`        // bytes
	Circuit    string    `json:"circuit"`     // only synced within this circuit
	SourceNode string    `json:"source_node"` // original node that has this file
	Nodes      []string  `json:"nodes"`       // nodes that registered matching content; not transfer receipts
	Version    int       `json:"version"`     // increment on each change
	UpdatedAt  time.Time `json:"updated_at"`
}

// SyncConfig controls how files are replicated across a circuit.
type SyncConfig struct {
	ReplicationFactor int           `json:"replication_factor"` // how many copies (default 2)
	AutoSyncInterval  time.Duration `json:"auto_sync_interval"` // how often to check for changes
	ExcludePatterns   []string      `json:"exclude_patterns"`   // file patterns to NEVER sync
	MaxFileSize       uint64        `json:"max_file_size"`      // max bytes for a single file
	CircuitOnly       bool          `json:"circuit_only"`       // only sync within same circuit
}

// DefaultSyncConfig provides sensible defaults.
var DefaultSyncConfig = SyncConfig{
	ReplicationFactor: 2,
	AutoSyncInterval:  5 * time.Minute,
	ExcludePatterns:   []string{"*.tmp", "*.log", "*.cache", ".git/*", "node_modules/*"},
	MaxFileSize:       500 * 1024 * 1024, // 500 MB
	CircuitOnly:       true,
}

// ── Storage Controller ──

// StorageController tracks registrations within each circuit and proposes sync peers.
// Quarantine removes holder registrations, not files on the remote filesystem.
type StorageController struct {
	manager     *fleet.Manager
	config      SyncConfig
	files       map[string]*FileEntry // circuit + NUL + hash → registration
	filesByNode map[string][]string   // nodeID → list of circuit-scoped file keys
	mu          sync.RWMutex
	stopCh      chan struct{}
	stopOnce    sync.Once
}

// NewStorageController creates a storage controller.
func NewStorageController(manager *fleet.Manager) *StorageController {
	return &StorageController{
		manager:     manager,
		config:      DefaultSyncConfig,
		files:       make(map[string]*FileEntry),
		filesByNode: make(map[string][]string),
		stopCh:      make(chan struct{}),
	}
}

// Start begins the sync loop.
func (sc *StorageController) Start() {
	slog.Info("Storage controller started", "interval", sc.config.AutoSyncInterval, "replication", sc.config.ReplicationFactor, "circuit_only", sc.config.CircuitOnly)
	ticker := time.NewTicker(sc.config.AutoSyncInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			sc.reconcile()
		case <-sc.stopCh:
			return
		}
	}
}

// Stop stops the controller.
func (sc *StorageController) Stop() {
	sc.stopOnce.Do(func() { close(sc.stopCh) })
}

// RegisterFile validates a caller-supplied content registration.
// A registration is not proof of a transfer or of durable remote storage.
func (sc *StorageController) RegisterFile(nodeID, path string, size uint64, content []byte) (*FileEntry, error) {
	if sc.manager == nil {
		return nil, fmt.Errorf("storage: fleet manager unavailable")
	}
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, 0) {
		return nil, fmt.Errorf("storage: invalid file path")
	}
	if size != uint64(len(content)) {
		return nil, fmt.Errorf("storage: content length %d does not match declared size %d", len(content), size)
	}
	// Compute SHA-256 hash
	hasher := sha256.New()
	if content != nil {
		hasher.Write(content)
	}
	hash := hex.EncodeToString(hasher.Sum(nil))

	n := sc.manager.GetNode(nodeID)
	if n == nil {
		return nil, fmt.Errorf("node %s not found", nodeID)
	}
	if n.Status == fleet.StatusQuarantined {
		return nil, fmt.Errorf("storage: node %s is quarantined", nodeID)
	}
	circuit := n.Group
	if circuit == "" {
		circuit = "default"
	}

	// Check file size limit
	if size > sc.config.MaxFileSize {
		return nil, fmt.Errorf("file too large: %d bytes (max %d)", size, sc.config.MaxFileSize)
	}

	// Check exclude patterns
	if sc.isExcluded(path) {
		slog.Info("File excluded by pattern", "path", path)
		return nil, nil
	}

	sc.mu.Lock()
	defer sc.mu.Unlock()

	// Check if we already have this exact file (dedup)
	key := circuit + "\x00" + hash
	if existing, ok := sc.files[key]; ok {
		// Same content, just add this node to the node list
		sc.addNodeToFileLocked(existing, nodeID)
		// Register sync target between nodes in same circuit
		sc.registerSyncTargetsLocked(nodeID, circuit)
		return cloneFileEntry(existing), nil
	}

	// New file entry
	entry := &FileEntry{
		Path:       path,
		Hash:       hash,
		Size:       size,
		Circuit:    circuit,
		SourceNode: nodeID,
		Nodes:      []string{nodeID},
		Version:    1,
		UpdatedAt:  time.Now(),
	}
	sc.files[key] = entry

	// Track by node
	sc.filesByNode[nodeID] = append(sc.filesByNode[nodeID], key)

	// Register sync targets
	sc.registerSyncTargetsLocked(nodeID, circuit)

	slog.Info("File registered", "path", path, "hash", hash[:12], "size", size, "circuit", circuit)
	return cloneFileEntry(entry), nil
}

// reconcile removes quarantined registrations and selects candidate sync peers.
// Only RegisterFile adds holders; selecting a target does not acknowledge a copy.
func (sc *StorageController) reconcile() {
	sc.mu.Lock()
	defer sc.mu.Unlock()

	if sc.manager == nil {
		return
	}
	quarantined := sc.manager.GetQuarantinedNodes()
	quarantineMap := make(map[string]bool)
	for _, q := range quarantined {
		quarantineMap[q.ID] = true
	}

	for hash, entry := range sc.files {
		// ── Rollback files from quarantined nodes ──
		changed := false
		filtered := make([]string, 0, len(entry.Nodes))
		for _, nodeID := range entry.Nodes {
			if quarantineMap[nodeID] {
				slog.Warn("Removing quarantined file registration", "path", entry.Path, "node", nodeID)
				changed = true
				// Remove from node's file list
				sc.removeFileFromNodeLocked(nodeID, hash)
			} else {
				filtered = append(filtered, nodeID)
			}
		}
		if changed {
			entry.Nodes = filtered
		}

		// ── Ensure replication factor ──
		if len(entry.Nodes) > 0 && len(entry.Nodes) < sc.config.ReplicationFactor {
			// Find more nodes in the same circuit to replicate to
			available := sc.findAvailableNodesLocked(entry.Circuit, entry.Nodes)
			needed := sc.config.ReplicationFactor - len(entry.Nodes)
			for i := 0; i < needed && i < len(available); i++ {
				target := available[i]
				source := entry.Nodes[0]
				sc.manager.AddSyncTarget(source, target)
				slog.Info("Storage sync candidate selected; transfer unacknowledged", "source", source, "target", target, "hash", entry.Hash[:12], "circuit", entry.Circuit)
			}
		}
	}
}

// findAvailableNodesLocked returns nodes in a circuit that aren't already holding a file.
func (sc *StorageController) findAvailableNodesLocked(circuit string, exclude []string) []string {
	excludeMap := make(map[string]bool)
	for _, e := range exclude {
		excludeMap[e] = true
	}

	nodes := sc.manager.ListNodesInGroup(circuit)
	var available []string
	for _, n := range nodes {
		if excludeMap[n.ID] {
			continue
		}
		if n.Status == fleet.StatusAlive || n.Status == fleet.StatusOverloaded {
			// Prefer nodes with "storage" or "full" offering
			if n.Offering.Type == fleet.OfferingStorage || n.Offering.Type == fleet.OfferingFull || n.Offering.Type == "" {
				available = append(available, n.ID)
			}
		}
	}

	// Sort to make selection deterministic (pick same nodes for related files)
	sort.Strings(available)
	return available
}

// registerSyncTargetsLocked adds sync relationships between nodes in the same circuit.
func (sc *StorageController) registerSyncTargetsLocked(nodeID, circuit string) {
	nodes := sc.manager.ListNodesInGroup(circuit)
	for _, n := range nodes {
		if n.ID != nodeID && n.Status == fleet.StatusAlive {
			// Only sync with storage-capable nodes
			if n.Offering.Type == fleet.OfferingStorage || n.Offering.Type == fleet.OfferingFull || n.Offering.Type == "" {
				sc.manager.AddSyncTarget(nodeID, n.ID)
				sc.manager.AddSyncTarget(n.ID, nodeID)
			}
		}
	}
}

// addNodeToFileLocked adds a node to a file entry's node list.
func (sc *StorageController) addNodeToFileLocked(entry *FileEntry, nodeID string) {
	for _, n := range entry.Nodes {
		if n == nodeID {
			return
		}
	}
	entry.Nodes = append(entry.Nodes, nodeID)
	sc.filesByNode[nodeID] = append(sc.filesByNode[nodeID], entry.Circuit+"\x00"+entry.Hash)
}

// removeFileFromNodeLocked removes a file hash from a node's file list.
func (sc *StorageController) removeFileFromNodeLocked(nodeID, hash string) {
	hashes := sc.filesByNode[nodeID]
	filtered := make([]string, 0, len(hashes))
	for _, h := range hashes {
		if h != hash {
			filtered = append(filtered, h)
		}
	}
	sc.filesByNode[nodeID] = filtered
}

// isExcluded checks if a path matches any exclude pattern.
func (sc *StorageController) isExcluded(path string) bool {
 normalized := pathpkg.Clean(strings.ReplaceAll(path, "\\", "/"))
 parts := strings.Split(normalized,"/")
 for _, pattern := range sc.config.ExcludePatterns {
  pattern = strings.ReplaceAll(pattern,"\\","/")
  for i := range parts {
   if matched,_:=pathpkg.Match(pattern,strings.Join(parts[i:],"/"));matched{return true}
   if strings.HasSuffix(pattern,"/*") {
    directory:=strings.TrimSuffix(pattern,"/*");count:=len(strings.Split(directory,"/"))
    if i+count<len(parts) {if matched,_:=pathpkg.Match(directory,strings.Join(parts[i:i+count],"/"));matched{return true}}
   }
  }
 }
 return false
}

func cloneFileEntry(entry *FileEntry) *FileEntry {
	cp := *entry
	cp.Nodes = append([]string(nil), entry.Nodes...)
	return &cp
}

// GetFilesInCircuit returns all files registered in a circuit.
func (sc *StorageController) GetFilesInCircuit(circuit string) []*FileEntry {
	sc.mu.RLock()
	defer sc.mu.RUnlock()

	var out []*FileEntry
	for _, entry := range sc.files {
		if entry.Circuit == circuit {
			cp := *entry
			cpy := make([]string, len(entry.Nodes))
			copy(cpy, entry.Nodes)
			cp.Nodes = cpy
			out = append(out, &cp)
		}
	}
	return out
}

// GetNodeFileCount returns content registrations, not verified durable copies.
func (sc *StorageController) GetNodeFileCount(nodeID string) int {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	return len(sc.filesByNode[nodeID])
}

// GetCircuitStorageSummary returns storage usage per circuit.
func (sc *StorageController) GetCircuitStorageSummary() map[string]struct {
	Files     int    `json:"files"`
	TotalSize uint64 `json:"total_size"`
	Nodes     int    `json:"nodes"`
} {
	sc.mu.RLock()
	defer sc.mu.RUnlock()

	summary := make(map[string]struct {
		Files     int    `json:"files"`
		TotalSize uint64 `json:"total_size"`
		Nodes     int    `json:"nodes"`
	})

	holders := make(map[string]map[string]bool)
	for _, entry := range sc.files {
		s := summary[entry.Circuit]
		s.Files++
		s.TotalSize += entry.Size
		if holders[entry.Circuit] == nil {
			holders[entry.Circuit] = make(map[string]bool)
		}
		for _, node := range entry.Nodes {
			holders[entry.Circuit][node] = true
		}
		s.Nodes = len(holders[entry.Circuit])
		summary[entry.Circuit] = s
	}

	return summary
}
