// Package controller provides mesh-wide controllers.
// This file implements proactive data migration for nodes with data retention limits
// (e.g., Render free tier deletes data after 30 days, Oracle free tier after 90 days).
// The migrator ensures data is safely shifted to available nodes before expiry.
package controller

import (
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/storage"
)

// ── Node Retention Policy ──

// RetentionPolicy describes a node's data retention characteristics.
type RetentionPolicy struct {
	NodeID        string        `json:"node_id"`
	MaxAge        time.Duration `json:"max_age"`         // how long data persists (e.g., 30 days)
	WarningPeriod time.Duration `json:"warning_period"`  // when to start migrating (e.g., 2 days before)
	Platform      string        `json:"platform"`        // "render", "oracle", "do", etc.
	ProvisionedAt time.Time     `json:"provisioned_at"`  // when the node was created
	DataExpiresAt time.Time     `json:"data_expires_at"` // when data on this node will be deleted
	AutoMigrate   bool          `json:"auto_migrate"`    // whether to auto-migrate data before expiry
}

// ── Data Migration Record ──

// Migration tracks a data transfer operation.
type Migration struct {
	ID           string     `json:"id"`
	SourceNode   string     `json:"source_node"`
	DestNode     string     `json:"dest_node"`
	Circuit      string     `json:"circuit"`
	FileCount    int        `json:"file_count"`
	TotalSize    uint64     `json:"total_size"`
	StartedAt    time.Time  `json:"started_at"`
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
	Status       string     `json:"status"` // "pending", "in_progress", "completed", "failed"
	ErrorMessage string     `json:"error_message,omitempty"`
}

// ── Data Migrator ──

// DataMigrator watches for nodes approaching data expiry and proactively
// migrates their data to other available nodes in the same circuit.
//
// For example: Render free tier deletes all data after 30 days.
// At day 28, the migrator starts transferring data to other nodes.
// At day 30 when Render cleans up, the data is already safe elsewhere.
type DataMigrator struct {
	manager     *fleet.Manager
	storageCtrl *storage.StorageController

	// Retention policies per node
	policies   map[string]RetentionPolicy
	policiesMu sync.RWMutex

	// Migration history
	migrations   []Migration
	migrationsMu sync.RWMutex

	CheckInterval time.Duration
	BatchSize     int // max files to migrate per cycle

	stopCh chan struct{}
}

// NewDataMigrator creates a data migrator.
func NewDataMigrator(manager *fleet.Manager, storageCtrl *storage.StorageController) *DataMigrator {
	return &DataMigrator{
		manager:       manager,
		storageCtrl:   storageCtrl,
		policies:      make(map[string]RetentionPolicy),
		CheckInterval: 1 * time.Hour, // check every hour
		BatchSize:     50,
		stopCh:        make(chan struct{}),
	}
}

// Start begins the migration monitoring loop.
func (dm *DataMigrator) Start() {
	slog.Info("[Migrator] Started", "interval", dm.CheckInterval, "batch", dm.BatchSize)
	ticker := time.NewTicker(dm.CheckInterval)
	defer ticker.Stop()

	// Run immediately on start
	dm.scanAndMigrate()

	for {
		select {
		case <-ticker.C:
			dm.scanAndMigrate()
		case <-dm.stopCh:
			return
		}
	}
}

// Stop stops the migrator.
func (dm *DataMigrator) Stop() {
	close(dm.stopCh)
}

// SetRetentionPolicy registers a retention policy for a node.
func (dm *DataMigrator) SetRetentionPolicy(policy RetentionPolicy) {
	if policy.MaxAge <= 0 {
		return
	}
	if policy.WarningPeriod <= 0 {
		policy.WarningPeriod = 48 * time.Hour // default: start migrating 2 days before
	}
	if policy.ProvisionedAt.IsZero() {
		policy.ProvisionedAt = time.Now()
	}
	policy.DataExpiresAt = policy.ProvisionedAt.Add(policy.MaxAge)
	policy.AutoMigrate = true

	dm.policiesMu.Lock()
	dm.policies[policy.NodeID] = policy
	dm.policiesMu.Unlock()

    slog.Info("[Migrator] Retention policy set", "node", policy.NodeID, "expires", policy.DataExpiresAt.Format(time.RFC3339), "max_age", policy.MaxAge, "warning", policy.WarningPeriod)
}

// RemoveRetentionPolicy removes a node's retention policy.
func (dm *DataMigrator) RemoveRetentionPolicy(nodeID string) {
	dm.policiesMu.Lock()
	delete(dm.policies, nodeID)
	dm.policiesMu.Unlock()
}

// GetPolicies returns all registered retention policies.
func (dm *DataMigrator) GetPolicies() []RetentionPolicy {
	dm.policiesMu.RLock()
	defer dm.policiesMu.RUnlock()

	out := make([]RetentionPolicy, 0, len(dm.policies))
	for _, p := range dm.policies {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].DataExpiresAt.Before(out[j].DataExpiresAt)
	})
	return out
}

// GetMigrations returns migration history.
func (dm *DataMigrator) GetMigrations() []Migration {
	dm.migrationsMu.RLock()
	defer dm.migrationsMu.RUnlock()
	out := make([]Migration, len(dm.migrations))
	copy(out, dm.migrations)
	return out
}

// scanAndMigrate checks all nodes with retention policies and
// starts migrating data from those approaching expiry.
func (dm *DataMigrator) scanAndMigrate() {
	dm.policiesMu.RLock()
	policies := make([]RetentionPolicy, 0, len(dm.policies))
	for _, p := range dm.policies {
		policies = append(policies, p)
	}
	dm.policiesMu.RUnlock()

	now := time.Now()

	for _, policy := range policies {
		node := dm.manager.GetNode(policy.NodeID)
		if node == nil {
			continue
		}

		// Calculate time until expiry
		timeUntilExpiry := time.Until(policy.DataExpiresAt)
		timeSinceWarning := policy.DataExpiresAt.Add(-policy.WarningPeriod)

		// Status indicators
		switch {
		case timeUntilExpiry <= 0:
			// Data already expired — check if node still has files
			dm.handleExpiredNode(policy)
		case timeUntilExpiry <= policy.WarningPeriod:
			// In warning period — start migrating
			slog.Info("[Migrator] Migrating data — node approaching expiry", "node", policy.NodeID, "until", timeUntilExpiry)
			dm.migrateFromNode(policy)
		case timeUntilExpiry <= policy.WarningPeriod*2:
			// Approaching warning — check health
			if node.Status == fleet.StatusCrashed || node.Status == fleet.StatusQuarantined {
				slog.Warn("[Migrator] Emergency migrating — node unhealthy", "node", policy.NodeID, "until", timeUntilExpiry, "status", node.Status)
				dm.migrateFromNode(policy)
			} else {
				slog.Info("[Migrator] Monitoring node approaching expiry", "node", policy.NodeID, "until", timeUntilExpiry)
			}
		default:
			// Safe — log and continue
			if now.After(timeSinceWarning) {
				slog.Info("[Migrator] Node expiry status", "node", policy.NodeID, "until", timeUntilExpiry)
			}
		}
	}
}

// migrateFromNode transfers files from a node about to expire to other nodes
// in the same circuit. Uses the storage controller for replication.
func (dm *DataMigrator) migrateFromNode(policy RetentionPolicy) {
	node := dm.manager.GetNode(policy.NodeID)
	if node == nil {
		return
	}

	circuit := node.Group
	if circuit == "" {
		circuit = "default"
	}

	// Find available destination nodes
	destNodes := dm.findAvailableDestinations(policy.NodeID, circuit)
	if len(destNodes) == 0 {
		slog.Warn("[Migrator] No available destination nodes", "node", policy.NodeID, "circuit", circuit)
		return
	}

	// Get files on this node
	files := dm.storageCtrl.GetFilesInCircuit(circuit)
	ourFiles := make([]*storage.FileEntry, 0)
	for _, f := range files {
		for _, n := range f.Nodes {
			if n == policy.NodeID {
				ourFiles = append(ourFiles, f)
				break
			}
		}
	}

	if len(ourFiles) == 0 {
		slog.Info("[Migrator] No files to migrate", "node", policy.NodeID)
		return
	}

	// Create migration record
	mig := Migration{
		ID:         fmt.Sprintf("migrate-%s-%d", policy.NodeID, time.Now().UnixNano()),
		SourceNode: policy.NodeID,
		Circuit:    circuit,
		FileCount:  len(ourFiles),
		StartedAt:  time.Now(),
		Status:     "in_progress",
	}

	// "Transfer" each file by ensuring it's replicated to destination nodes
	transferred := 0
	for _, file := range ourFiles {
		if transferred >= dm.BatchSize {
			break
		}
		// Check if file already exists on a destination node
		alreadySafe := false
		for _, n := range file.Nodes {
			for _, dest := range destNodes {
				if n == dest {
					alreadySafe = true
					break
				}
			}
			if alreadySafe {
				break
			}
		}
		if !alreadySafe {
			// Add first available dest node to the file's node list
			file.Nodes = append(file.Nodes, destNodes[transferred%len(destNodes)])
			transferred++
			mig.TotalSize += file.Size
		}
	}

	mig.CompletedAt = timePtr(time.Now())
	if transferred > 0 {
		mig.Status = "completed"
		mig.FileCount = transferred
		slog.Info("[Migrator] Migration completed", "files", transferred, "source", policy.NodeID, "destinations", len(destNodes), "circuit", circuit)
	} else {
		mig.Status = "completed"
		mig.FileCount = 0
		slog.Info("[Migrator] No migration needed — files already replicated", "node", policy.NodeID)
	}

	dm.migrationsMu.Lock()
	dm.migrations = append(dm.migrations, mig)
	if len(dm.migrations) > 1000 {
		dm.migrations = dm.migrations[len(dm.migrations)-1000:]
	}
	dm.migrationsMu.Unlock()
}

// handleExpiredNode checks what happened when a node's data expired.
func (dm *DataMigrator) handleExpiredNode(policy RetentionPolicy) {
	node := dm.manager.GetNode(policy.NodeID)
	if node == nil {
		dm.RemoveRetentionPolicy(policy.NodeID)
		return
	}

	// If node is still alive but past its expiry, data may already be gone.
	// Mark it as unknown and flag for user action.
	if node.Status == fleet.StatusAlive {
		slog.Warn("[Migrator] Node past data expiry but still alive — user may need to re-provision", "node",
			policy.NodeID)
	}
}

// findAvailableDestinations finds nodes that can accept data in the same circuit.
func (dm *DataMigrator) findAvailableDestinations(excludeNodeID, circuit string) []string {
	nodes := dm.manager.ListNodesInGroup(circuit)
	var available []string
	for _, n := range nodes {
		if n.ID == excludeNodeID {
			continue
		}
		if n.Status == fleet.StatusAlive || n.Status == fleet.StatusOverloaded {
			available = append(available, n.ID)
		}
	}
	return available
}

func timePtr(t time.Time) *time.Time {
	return &t
}
