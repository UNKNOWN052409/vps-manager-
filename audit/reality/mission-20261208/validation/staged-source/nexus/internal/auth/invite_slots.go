// Package auth provides resource slot management for invite-based quota system.
//
// Slot-based invite limits:
//
//	free          (0/20)  — 20 slots max, any provider
//	ssh_vps       (0/10)  — 10 slots max
//	vps_small     (0/10)  — VPS <1 core, 10 slots max
//	vps_large     (0/10)  — VPS >1 core, 10 slots max
//	notebook      (0/5)   — Colab, Lightning AI, etc., 5 slots max
//	same_company  (0/2)   — 2 slots if same provider/domain, unlimited if different
package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// ── Resource Types ──

// ResourceType identifies the kind of compute resource.
type ResourceType string

const (
	ResourceFree     ResourceType = "free"
	ResourceSSHVPS   ResourceType = "ssh_vps"
	ResourceVPSSmall ResourceType = "vps_small"
	ResourceVPSLarge ResourceType = "vps_large"
	ResourceNotebook ResourceType = "notebook"
)

// AllResourceTypes lists every resource type.
var AllResourceTypes = []ResourceType{
	ResourceFree,
	ResourceSSHVPS,
	ResourceVPSSmall,
	ResourceVPSLarge,
	ResourceNotebook,
}

// DefaultSlotLimits returns the default slot quotas per resource type.
func DefaultSlotLimits() map[ResourceType]int {
	return map[ResourceType]int{
		ResourceFree:     20, // 20 free slots
		ResourceSSHVPS:   10, // 10 SSH VPS slots
		ResourceVPSSmall: 10, // 10 VPS (<1 core) slots
		ResourceVPSLarge: 10, // 10 VPS (>1 core) slots
		ResourceNotebook: 5,  // 5 notebook slots
	}
}

// ── Resource Slot ──

// ResourceSlot tracks quota for one resource type within an invite.
type ResourceSlot struct {
	ResourceType     ResourceType `json:"resource_type"`
	MaxSlots         int          `json:"max_slots"`          // how many slots allowed
	UsedSlots        int          `json:"used_slots"`         // how many currently used
	SameCompanyLimit int          `json:"same_company_limit"` // 2 for same company
}

// SlotUsage records a single slot usage (one redeemed Cell).
type SlotUsage struct {
	ID           int64        `json:"id"`
	InviteToken  string       `json:"invite_token"`
	ResourceType ResourceType `json:"resource_type"`
	CellID       string       `json:"cell_id"`
	Company      string       `json:"company"` // detected domain/provider
	RedeemedAt   time.Time    `json:"renewed_at"`
}

// ── Extended Invite ──

// ExtendedInvite extends the base Invite with slot and usage tracking.
type ExtendedInvite struct {
	Token     string    `json:"token"`
	CreatedBy string    `json:"created_by"`
	Label     string    `json:"label"`
	ExpiresAt time.Time `json:"expires_at"`
	Used      bool      `json:"used"`
	MaxUses   int       `json:"max_uses"`  // 0 = unlimited
	UseCount  int       `json:"use_count"` // current number of redemptions

	// Resource slot limits
	Slots []ResourceSlot `json:"slots"`
}

// ── Slot Manager ──

// SlotManager manages resource slot quotas and invite usage.
type SlotManager struct {
	mu     sync.RWMutex
	db     *sql.DB
	limits map[ResourceType]int // default global slot limits
}

// NewSlotManager creates a slot manager that shares the auth DB.
func NewSlotManager(db *sql.DB) (*SlotManager, error) {
	sm := &SlotManager{
		db:     db,
		limits: DefaultSlotLimits(),
	}

	// Create slot tracking tables
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS invite_usage (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			invite_token  TEXT NOT NULL,
			resource_type TEXT NOT NULL,
			cell_id       TEXT NOT NULL UNIQUE,
			company       TEXT DEFAULT '',
			redeemed_at   TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (invite_token) REFERENCES invites(token)
		);
		CREATE TABLE IF NOT EXISTS slot_limits (
			resource_type TEXT PRIMARY KEY,
			max_slots     INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE IF NOT EXISTS invite_slot_limits (
			invite_token  TEXT NOT NULL,
			resource_type TEXT NOT NULL,
			max_slots     INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (invite_token, resource_type),
			FOREIGN KEY (invite_token) REFERENCES invites(token)
		);
	`)
	if err != nil {
		return nil, fmt.Errorf("slot tables: %w", err)
	}

	// Seed default limits
	for _, rt := range AllResourceTypes {
		db.Exec("INSERT OR IGNORE INTO slot_limits (resource_type, max_slots) VALUES (?, ?)",
			string(rt), sm.limits[rt])
	}

	return sm, nil
}

// ── Invite Creation with Slots ──

// CreateInviteWithSlots creates an invite with max-use and per-resource slot limits.
func (sm *SlotManager) CreateInviteWithSlots(createdBy, label string, expiry time.Duration,
	maxUses int, slotLimits map[ResourceType]int) (*ExtendedInvite, error) {

	tokenBytes := make([]byte, inviteTokenBytes)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("token: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)

	if expiry <= 0 {
		expiry = defaultInviteExpiry
	}

	// Start transaction
	tx, err := sm.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Insert invite
	_, err = tx.Exec(
		"INSERT INTO invites (token, created_by, label, expires_at, max_uses, use_count) VALUES (?, ?, ?, ?, ?, 0)",
		token, createdBy, label, time.Now().Add(expiry).Format("2006-01-02 15:04:05"), maxUses)
	if err != nil {
		return nil, fmt.Errorf("save invite: %w", err)
	}

	// Persist invite-specific slot limits. Defaults are materialized so redemption
	// never silently falls back to a changed global value for an already-minted invite.
	slots := make([]ResourceSlot, 0, len(AllResourceTypes))
	for _, rt := range AllResourceTypes {
		maxSlots := sm.limits[rt]
		if override, ok := slotLimits[rt]; ok {
			maxSlots = override
		}
		if _, err := tx.Exec(
			"INSERT INTO invite_slot_limits (invite_token, resource_type, max_slots) VALUES (?, ?, ?)",
			token, string(rt), maxSlots,
		); err != nil {
			return nil, fmt.Errorf("save invite slot limit: %w", err)
		}
		slots = append(slots, ResourceSlot{
			ResourceType:     rt,
			MaxSlots:         maxSlots,
			UsedSlots:        0,
			SameCompanyLimit: 2,
		})
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}

	invite := &ExtendedInvite{
		Token:     token,
		CreatedBy: createdBy,
		Label:     label,
		ExpiresAt: time.Now().Add(expiry),
		Used:      false,
		MaxUses:   maxUses,
		UseCount:  0,
		Slots:     slots,
	}

	slog.Info("Invite created", "token_prefix", token[:8], "max_uses", maxUses, "slot_count", len(slots))
	return invite, nil
}

// ── Redemption with Slot Check ──

func parseInviteSlotTime(raw string) (time.Time, error) {
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05",
	}
	var lastErr error
	for _, layout := range layouts {
		parsed, err := time.Parse(layout, raw)
		if err == nil {
			return parsed, nil
		}
		lastErr = err
	}
	return time.Time{}, lastErr
}
// RedeemSlot attempts to redeem an invite slot for a specific resource type.
// Returns error if quota exhausted or invite invalid.
func (sm *SlotManager) inviteLimit(token string, resourceType ResourceType) (int, error) {
	var limit int
	err := sm.db.QueryRow(
		"SELECT max_slots FROM invite_slot_limits WHERE invite_token=? AND resource_type=?",
		token, string(resourceType),
	).Scan(&limit)
	if err == nil {
		return limit, nil
	}
	if err != sql.ErrNoRows {
		return 0, fmt.Errorf("read invite slot limit: %w", err)
	}
	if defaultLimit, ok := sm.limits[resourceType]; ok {
		return defaultLimit, nil
	}
	return 0, fmt.Errorf("unknown resource type %q", resourceType)
}

func (sm *SlotManager) RedeemSlot(token, cellID, company string, resourceType ResourceType) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if token == "" || cellID == "" {
		return fmt.Errorf("invite token and cell_id are required")
	}

	ctx := context.Background()
	conn, err := sm.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire db connection: %w", err)
	}
	defer conn.Close()

	// BEGIN IMMEDIATE takes SQLite's write lock before quota reads, making the
	// read-check-insert-update sequence atomic across concurrent redeemers.
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin immediate tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			conn.ExecContext(ctx, "ROLLBACK")
		}
	}()

	var maxUses, useCount int
	var expires string
	var used bool
	err = conn.QueryRowContext(ctx,
		"SELECT used, max_uses, use_count, expires_at FROM invites WHERE token=?",
		token,
	).Scan(&used, &maxUses, &useCount, &expires)
	if err != nil {
		return fmt.Errorf("invite not found")
	}
	if used {
		return fmt.Errorf("invite already fully used")
	}
	expiresAt, err := parseInviteSlotTime(expires)
	if err != nil {
		return fmt.Errorf("invalid invite expiry: %w", err)
	}
	if time.Now().After(expiresAt) {
		return fmt.Errorf("invite expired")
	}
	if maxUses > 0 && useCount >= maxUses {
		return fmt.Errorf("invite max uses (%d) exhausted", maxUses)
	}

	var existing int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM invite_usage WHERE cell_id=?", cellID).Scan(&existing); err != nil {
		return fmt.Errorf("check existing cell: %w", err)
	}
	if existing > 0 {
		return fmt.Errorf("cell %s already registered with another invite", cellID)
	}

	var limit int
	err = conn.QueryRowContext(ctx,
		"SELECT max_slots FROM invite_slot_limits WHERE invite_token=? AND resource_type=?",
		token, string(resourceType),
	).Scan(&limit)
	if err == sql.ErrNoRows {
		var ok bool
		if limit, ok = sm.limits[resourceType]; !ok {
			return fmt.Errorf("unknown resource type %q", resourceType)
		}
	} else if err != nil {
		return fmt.Errorf("read invite slot limit: %w", err)
	}
	if limit < 0 {
		return fmt.Errorf("resource %s has invalid negative slot limit (%d)", resourceType, limit)
	}

	var currentUsage int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM invite_usage WHERE invite_token=? AND resource_type=?", token, string(resourceType)).Scan(&currentUsage); err != nil {
		return fmt.Errorf("count resource usage: %w", err)
	}
	if currentUsage >= limit {
		return fmt.Errorf("resource %s slot limit (%d) reached for invite", resourceType, limit)
	}

	if company != "" {
		var sameCompanyCount int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM invite_usage WHERE invite_token=? AND company=?", token, company).Scan(&sameCompanyCount); err != nil {
			return fmt.Errorf("count same-company usage: %w", err)
		}
		if sameCompanyCount >= 2 {
			return fmt.Errorf("same company limit (2) reached for %s on this invite — use a different provider", company)
		}
	}

	if _, err := conn.ExecContext(ctx,
		"INSERT INTO invite_usage (invite_token, resource_type, cell_id, company) VALUES (?, ?, ?, ?)",
		token, string(resourceType), cellID, company,
	); err != nil {
		return fmt.Errorf("record usage: %w", err)
	}

	newCount := useCount + 1
	newUsed := 0
	if maxUses > 0 && newCount >= maxUses {
		newUsed = 1
	}
	res, err := conn.ExecContext(ctx, "UPDATE invites SET use_count=?, used=? WHERE token=? AND use_count=?", newCount, newUsed, token, useCount)
	if err != nil {
		return fmt.Errorf("update invite: %w", err)
	}
	if rows, err := res.RowsAffected(); err != nil || rows != 1 {
		if err != nil {
			return fmt.Errorf("read invite update count: %w", err)
		}
		return fmt.Errorf("invite redemption race detected")
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	committed = true

	slog.Info("Slot redeemed", "token_prefix", token[:8], "cell", cellID, "type", resourceType, "company", company, "use_count", newCount, "use_limit", maxUses)
	return nil
}

// ── Queries ──

// GetSlotUsage returns all slot usage records.
func (sm *SlotManager) GetSlotUsage() []SlotUsage {
	rows, err := sm.db.Query(
		"SELECT id, invite_token, resource_type, cell_id, company, redeemed_at FROM invite_usage ORDER BY redeemed_at DESC")
	if err != nil {
		return nil
	}
	defer rows.Close()

	var usages []SlotUsage
	for rows.Next() {
		var u SlotUsage
		var rt, redeemed string
		if err := rows.Scan(&u.ID, &u.InviteToken, &rt, &u.CellID, &u.Company, &redeemed); err != nil {
			continue
		}
		u.ResourceType = ResourceType(rt)
		u.RedeemedAt, _ = time.Parse("2006-01-02 15:04:05", redeemed)
		usages = append(usages, u)
	}
	return usages
}

// GetSlotStats returns slot usage statistics.
func (sm *SlotManager) GetSlotStats() map[string]interface{} {
	stats := make(map[string]interface{})
	for _, rt := range AllResourceTypes {
		var used int
		sm.db.QueryRow("SELECT COUNT(*) FROM invite_usage WHERE resource_type=?", string(rt)).Scan(&used)
		limit := sm.limits[rt]
		stats[string(rt)] = map[string]int{
			"used":  used,
			"limit": limit,
			"free":  limit - used,
		}
	}
	// Total slots
	var totalUsed int
	sm.db.QueryRow("SELECT COUNT(*) FROM invite_usage").Scan(&totalUsed)
	stats["total_used"] = totalUsed
	stats["total_limit"] = func() int {
		t := 0
		for _, l := range sm.limits {
			t += l
		}
		return t
	}()
	return stats
}

// DetectCompany extracts a company identifier from a provider or domain string.
// "render.com" → "render"
// "oracle.com" → "oracle"
// "192.168.1.1" → "unknown"
func DetectCompany(provider, domain string) string {
	if domain != "" {
		parts := strings.Split(domain, ".")
		if len(parts) >= 2 {
			return parts[len(parts)-2] // e.g., "render" from "render.com"
		}
		return domain
	}
	if provider != "" {
		provider = strings.ToLower(provider)
		// Map common providers to company
		providerMap := map[string]string{
			"render":       "render",
			"oracle":       "oracle",
			"hetzner":      "hetzner",
			"digitalocean": "digitalocean",
			"linode":       "linode",
			"vultr":        "vultr",
			"aws":          "aws",
			"gcp":          "gcp",
			"azure":        "azure",
			"colab":        "google",
			"kaggle":       "google",
			"lightning":    "lightning",
		}
		if company, ok := providerMap[provider]; ok {
			return company
		}
		return provider
	}
	return "unknown"
}

// SetSlotLimit overrides the global slot limit for a resource type.
func (sm *SlotManager) SetSlotLimit(rt ResourceType, limit int) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.limits[rt] = limit
	sm.db.Exec("INSERT OR REPLACE INTO slot_limits (resource_type, max_slots) VALUES (?, ?)", string(rt), limit)
}
