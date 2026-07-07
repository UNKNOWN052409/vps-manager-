// Package storage provides circuit-aware file replication across the mesh.
//
// Key design decisions:
//   - Files are only synced within the same circuit (no cross-circuit leak)
//   - Replication factor controls how many copies exist (default: 2)
//   - Content-addressed deduplication (same file hash = one copy per circuit)
//   - Files from quarantined nodes are automatically rolled back
//   - No central file server — nodes transfer directly via SSH/rsync
package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// ── File Manifest ──

// FileEntry tracks a single file in the mesh storage.
// Each file is content-addressed by its hash.
type FileEntry struct {
	Path       string    `json:"path"`        // original path on source node
	Hash       string    `json:"hash"`        // SHA-256 of content
	Size       uint64    `json:"size"`        // bytes
	Circuit    string    `json:"circuit"`     // only synced within this circuit
	SourceNode string    `json:"source_node"` // original node that has this file
	Nodes      []string  `json:"nodes"`       // all nodes currently holding this file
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

// StorageController manages file replication across circuits.
// It ensures:
//   - Files only sync within the same circuit
//   - Replication factor is maintained
//   - Quarantined nodes are removed as sync targets
//   - Files from quarantined nodes are rolled back
type StorageController struct {
	manager     *fleet.Manager
	config      SyncConfig
	files       map[string]*FileEntry // hash → FileEntry (content-addressed)
	filesByNode map[string][]string   // nodeID → list of file hashes
	mu          sync.RWMutex
	stopCh      chan struct{}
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
	log.Printf("[Storage] Controller started (interval=%v, replication=%d, circuit-only=%v)",
		sc.config.AutoSyncInterval, sc.config.ReplicationFactor, sc.config.CircuitOnly)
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
	close(sc.stopCh)
}

// RegisterFile registers a file for mesh replication.
// The file is hashed and added to the content-addressed store.
// It will be replicated to other nodes in the same circuit.
func (sc *StorageController) RegisterFile(nodeID, path string, size uint64, content []byte) (*FileEntry, error) {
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
		log.Printf("[Storage] File %s excluded by pattern", path)
		return nil, nil
	}

	sc.mu.Lock()
	defer sc.mu.Unlock()

	// Check if we already have this exact file (dedup)
	if existing, ok := sc.files[hash]; ok {
		// Same content, just add this node to the node list
		sc.addNodeToFileLocked(existing, nodeID)
		// Register sync target between nodes in same circuit
		sc.registerSyncTargetsLocked(nodeID, circuit)
		return existing, nil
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
	sc.files[hash] = entry

	// Track by node
	sc.filesByNode[nodeID] = append(sc.filesByNode[nodeID], hash)

	// Register sync targets
	sc.registerSyncTargetsLocked(nodeID, circuit)

	log.Printf("[Storage] Registered file %s (hash=%s, size=%d, circuit=%s)",
		path, hash[:12], size, circuit)
	return entry, nil
}

// Reconcile ensures the replication factor is met for all files.
// It also removes quarantined nodes from sync targets and rolls back their files.
func (sc *StorageController) reconcile() {
	sc.mu.Lock()
	defer sc.mu.Unlock()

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
				log.Printf("[Storage] 🚨 Rolling back file %s from quarantined node %s",
					entry.Path, nodeID)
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
		if len(entry.Nodes) < sc.config.ReplicationFactor {
			// Find more nodes in the same circuit to replicate to
			available := sc.findAvailableNodesLocked(entry.Circuit, entry.Nodes)
			needed := sc.config.ReplicationFactor - len(entry.Nodes)
			for i := 0; i < needed && i < len(available); i++ {
				target := available[i]
				entry.Nodes = append(entry.Nodes, target)
				sc.filesByNode[target] = append(sc.filesByNode[target], hash)
				sc.manager.AddSyncTarget(entry.SourceNode, target)
				log.Printf("[Storage] Replicating %s → %s (hash=%s, circuit=%s)",
					entry.SourceNode, target, hash[:12], entry.Circuit)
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
	sc.filesByNode[nodeID] = append(sc.filesByNode[nodeID], entry.Hash)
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
	for _, pattern := range sc.config.ExcludePatterns {
		if matched, _ := filepath.Match(pattern, filepath.Base(path)); matched {
			return true
		}
		if strings.HasPrefix(path, pattern) {
			return true
		}
	}
	return false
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

// GetNodeFileCount returns how many files a node is storing.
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

	for _, entry := range sc.files {
		s := summary[entry.Circuit]
		s.Files++
		s.TotalSize += entry.Size
		s.Nodes = len(entry.Nodes)
		summary[entry.Circuit] = s
	}

	return summary
}
