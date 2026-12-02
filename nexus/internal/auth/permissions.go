// Package auth provides a multi-user permission system for the Nexus mesh.
//
// Permission model:
//
//	Users (admin / member / guest)
//	  │
//	  ├── Device Permissions (per-device access rules)
//	  │     ├── screen.view      — can view the device's remote desktop
//	  │     ├── screen.control   — can send mouse/keyboard to the device
//	  │     ├── exec             — can run commands on the device
//	  │     ├── file.upload      — can upload files to the device
//	  │     ├── file.download    — can download files from the device
//	  │     ├── tunnel.access    — can tunnel through the device
//	  │     └── app.install      — can install apps on the device
//	  │
//	  └── Global Permissions (apply to all devices unless overridden)
//	        └── same structure as above
//
// Permission Templates let admins define reusable presets:
//   - "full-control"  → all permissions true
//   - "view-only"     → screen.view only
//   - "operator"      → screen.view + screen.control + exec
//   - "developer"     → exec + file.upload + file.download + app.install
//   - "no-access"     → all permissions false (default for new devices)
package auth

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// ── Permission Constants ──

const (
	// PermissionScreenView allows viewing the device's remote desktop (VNC read-only).
	PermissionScreenView = "screen.view"
	// PermissionScreenControl allows sending mouse/keyboard to the device (VNC full).
	PermissionScreenControl = "screen.control"
	// PermissionExec allows running commands on the device.
	PermissionExec = "exec"
	// PermissionFileUpload allows uploading files to the device.
	PermissionFileUpload = "file.upload"
	// PermissionFileDownload allows downloading files from the device.
	PermissionFileDownload = "file.download"
	// PermissionTunnelAccess allows tunneling network traffic through the device.
	PermissionTunnelAccess = "tunnel.access"
	// PermissionAppInstall allows installing/removing applications on the device.
	PermissionAppInstall = "app.install"

	// RoleAdmin has full access to everything.
	RoleAdmin = "admin"
	// RoleMember has access based on assigned permissions.
	RoleMember = "member"
	// RoleGuest has minimal access (can only access explicitly granted devices).
	RoleGuest = "guest"
)

// AllPermissions lists every known permission key.
var AllPermissions = []string{
	PermissionScreenView,
	PermissionScreenControl,
	PermissionExec,
	PermissionFileUpload,
	PermissionFileDownload,
	PermissionTunnelAccess,
	PermissionAppInstall,
}

// ── PermissionSet ──

// PermissionSet is a map of permission key → enabled/disabled.
type PermissionSet map[string]bool

// NewPermissionSet creates a PermissionSet with all permissions set to the given default.
func NewPermissionSet(defaultVal bool) PermissionSet {
	ps := make(PermissionSet)
	for _, p := range AllPermissions {
		ps[p] = defaultVal
	}
	return ps
}

// PermissionSetFromMap converts a raw map to a PermissionSet.
func PermissionSetFromMap(m map[string]interface{}) PermissionSet {
	ps := NewPermissionSet(false)
	for _, p := range AllPermissions {
		if v, ok := m[p]; ok {
			if b, ok := v.(bool); ok {
				ps[p] = b
			}
		}
	}
	return ps
}

// Clone returns a copy of the permission set.
func (ps PermissionSet) Clone() PermissionSet {
	out := make(PermissionSet, len(ps))
	for k, v := range ps {
		out[k] = v
	}
	return out
}

// Has checks if a specific permission is enabled.
func (ps PermissionSet) Has(perm string) bool {
	if ps == nil {
		return false
	}
	return ps[perm]
}

// Grant enables a permission.
func (ps PermissionSet) Grant(perm string) {
	ps[perm] = true
}

// Revoke disables a permission.
func (ps PermissionSet) Revoke(perm string) {
	ps[perm] = false
}

// ToMap returns the permission set as a plain map for JSON serialization.
func (ps PermissionSet) ToMap() map[string]bool {
	m := make(map[string]bool, len(ps))
	for k, v := range ps {
		m[k] = v
	}
	return m
}

// ── Built-in Templates ──

// Built-in permission templates.
var (
	TemplateFullControl = PermissionSet{
		PermissionScreenView:    true,
		PermissionScreenControl: true,
		PermissionExec:          true,
		PermissionFileUpload:    true,
		PermissionFileDownload:  true,
		PermissionTunnelAccess:  true,
		PermissionAppInstall:    true,
	}
	TemplateViewOnly = PermissionSet{
		PermissionScreenView:    true,
		PermissionScreenControl: false,
		PermissionExec:          false,
		PermissionFileUpload:    false,
		PermissionFileDownload:  false,
		PermissionTunnelAccess:  false,
		PermissionAppInstall:    false,
	}
	TemplateOperator = PermissionSet{
		PermissionScreenView:    true,
		PermissionScreenControl: true,
		PermissionExec:          true,
		PermissionFileUpload:    false,
		PermissionFileDownload:  false,
		PermissionTunnelAccess:  false,
		PermissionAppInstall:    false,
	}
	TemplateDeveloper = PermissionSet{
		PermissionScreenView:    false,
		PermissionScreenControl: false,
		PermissionExec:          true,
		PermissionFileUpload:    true,
		PermissionFileDownload:  true,
		PermissionTunnelAccess:  false,
		PermissionAppInstall:    true,
	}
	TemplateNoAccess = PermissionSet{
		PermissionScreenView:    false,
		PermissionScreenControl: false,
		PermissionExec:          false,
		PermissionFileUpload:    false,
		PermissionFileDownload:  false,
		PermissionTunnelAccess:  false,
		PermissionAppInstall:    false,
	}
)

// ── User ──

// User represents a user in the system.
type User struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	Role      string    `json:"role"` // "admin", "member", "guest"
	CreatedAt time.Time `json:"created_at"`
	Active    bool      `json:"active"`
}

// DevicePermission represents what a user can do with a specific device.
type DevicePermission struct {
	ID          int64         `json:"id"`
	UserID      string        `json:"user_id"`
	DeviceID    string        `json:"device_id"`
	Permissions PermissionSet `json:"permissions"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
}

// PermissionTemplate is a reusable named permission preset.
type PermissionTemplate struct {
	ID          int64         `json:"id"`
	Name        string        `json:"name"`
	Permissions PermissionSet `json:"permissions"`
}

// ── PermissionManager ──

// PermissionManager manages users, device permissions, and templates.
type PermissionManager struct {
	db *sql.DB
	mu sync.RWMutex

	// In-memory user cache
	users map[string]*User
	// In-memory permission cache: userID → deviceID → permissions
	perms map[string]map[string]*DevicePermission
}

// NewPermissionManager creates or opens the permissions database.
func NewPermissionManager(db *sql.DB) (*PermissionManager, error) {
	// Create tables
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS users (
			id         TEXT PRIMARY KEY,
			label      TEXT NOT NULL UNIQUE,
			role       TEXT NOT NULL DEFAULT 'member',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			active     INTEGER DEFAULT 1
		);
		CREATE TABLE IF NOT EXISTS device_permissions (
			id                INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id           TEXT NOT NULL,
			device_id         TEXT NOT NULL,
			can_view_screen   INTEGER DEFAULT 0,
			can_control_screen INTEGER DEFAULT 0,
			can_exec          INTEGER DEFAULT 0,
			can_upload        INTEGER DEFAULT 0,
			can_download      INTEGER DEFAULT 0,
			can_tunnel        INTEGER DEFAULT 0,
			can_install       INTEGER DEFAULT 0,
			created_at        TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at        TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(user_id, device_id),
			FOREIGN KEY(user_id) REFERENCES users(id)
		);
		CREATE TABLE IF NOT EXISTS permission_templates (
			id                INTEGER PRIMARY KEY AUTOINCREMENT,
			name              TEXT NOT NULL UNIQUE,
			can_view_screen   INTEGER DEFAULT 0,
			can_control_screen INTEGER DEFAULT 0,
			can_exec          INTEGER DEFAULT 0,
			can_upload        INTEGER DEFAULT 0,
			can_download      INTEGER DEFAULT 0,
			can_tunnel        INTEGER DEFAULT 0,
			can_install       INTEGER DEFAULT 0
		);
	`)
	if err != nil {
		return nil, fmt.Errorf("permissions db init: %w", err)
	}

	pm := &PermissionManager{
		db:    db,
		users: make(map[string]*User),
		perms: make(map[string]map[string]*DevicePermission),
	}

	// Seed default templates if empty
	pm.seedTemplates()
	// Load users into cache
	pm.loadUsers()

	return pm, nil
}

// seedTemplates inserts built-in templates if the table is empty.
func (pm *PermissionManager) seedTemplates() {
	var count int
	pm.db.QueryRow("SELECT COUNT(*) FROM permission_templates").Scan(&count)
	if count > 0 {
		return
	}

	templates := []struct {
		Name  string
		Perms PermissionSet
	}{
		{"full-control", TemplateFullControl},
		{"view-only", TemplateViewOnly},
		{"operator", TemplateOperator},
		{"developer", TemplateDeveloper},
		{"no-access", TemplateNoAccess},
	}

	for _, t := range templates {
		_, err := pm.db.Exec(
			`INSERT INTO permission_templates
			 (name, can_view_screen, can_control_screen, can_exec, can_upload, can_download, can_tunnel, can_install)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			t.Name,
			boolToInt(t.Perms[PermissionScreenView]),
			boolToInt(t.Perms[PermissionScreenControl]),
			boolToInt(t.Perms[PermissionExec]),
			boolToInt(t.Perms[PermissionFileUpload]),
			boolToInt(t.Perms[PermissionFileDownload]),
			boolToInt(t.Perms[PermissionTunnelAccess]),
			boolToInt(t.Perms[PermissionAppInstall]),
		)
		if err != nil {
			slog.Warn("Failed to seed template", "template", t.Name, "error", err)
		}
	}
	slog.Info("Seeded default templates", "count", len(templates))
}

// loadUsers loads users from DB into the in-memory cache.
func (pm *PermissionManager) loadUsers() {
	rows, err := pm.db.Query("SELECT id, label, role, created_at, active FROM users")
	if err != nil {
		return
	}
	defer rows.Close()

	pm.mu.Lock()
	defer pm.mu.Unlock()

	for rows.Next() {
		var u User
		var created string
		if err := rows.Scan(&u.ID, &u.Label, &u.Role, &created, &u.Active); err != nil {
			continue
		}
		u.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
		pm.users[u.ID] = &u
	}
}

// ── User Management ──

// CreateUser creates a new user.
func (pm *PermissionManager) CreateUser(label, role string) (*User, error) {
	if label == "" {
		return nil, fmt.Errorf("user label cannot be empty")
	}
	if role == "" {
		role = RoleMember
	}
	if role != RoleAdmin && role != RoleMember && role != RoleGuest {
		return nil, fmt.Errorf("invalid role: %s", role)
	}

	// Check uniqueness
	var exists int
	pm.db.QueryRow("SELECT COUNT(*) FROM users WHERE label=?", label).Scan(&exists)
	if exists > 0 {
		return nil, fmt.Errorf("user '%s' already exists", label)
	}

	// Generate ID
	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, fmt.Errorf("generate user ID: %w", err)
	}
	id := "user-" + hex.EncodeToString(idBytes)

	user := &User{
		ID:        id,
		Label:     label,
		Role:      role,
		CreatedAt: time.Now(),
		Active:    true,
	}

	_, err := pm.db.Exec(
		"INSERT INTO users (id, label, role, created_at, active) VALUES (?, ?, ?, ?, 1)",
		user.ID, user.Label, user.Role, user.CreatedAt.Format("2006-01-02 15:04:05"))
	if err != nil {
		return nil, fmt.Errorf("save user: %w", err)
	}

	pm.mu.Lock()
	pm.users[id] = user
	pm.mu.Unlock()

	slog.Info("Created user", "id", id, "label", label, "role", role)
	return user, nil
}

// GetUser returns a user by ID.
func (pm *PermissionManager) GetUser(id string) *User {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	return pm.users[id]
}

// GetUserByLabel returns a user by label.
func (pm *PermissionManager) GetUserByLabel(label string) *User {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	for _, u := range pm.users {
		if u.Label == label {
			return u
		}
	}
	return nil
}

// ListUsers returns all active users.
func (pm *PermissionManager) ListUsers() []*User {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	out := make([]*User, 0, len(pm.users))
	for _, u := range pm.users {
		if u.Active {
			out = append(out, u)
		}
	}
	return out
}

// DeleteUser removes a user by ID.
func (pm *PermissionManager) DeleteUser(id string) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	user, exists := pm.users[id]
	if !exists {
		return fmt.Errorf("user not found: %s", id)
	}

	// Soft delete
	_, err := pm.db.Exec("UPDATE users SET active=0 WHERE id=?", id)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	user.Active = false

	// Remove all device permissions for this user
	_, _ = pm.db.Exec("DELETE FROM device_permissions WHERE user_id=?", id)
	delete(pm.perms, id)

	slog.Info("Deleted user", "id", id, "label", user.Label)
	return nil
}

// ── Device Permissions ──

// SetDevicePermission sets (or updates) a user's permission for a specific device.
// If permissions is nil, the entry is removed (reset to default/no-access).
func (pm *PermissionManager) SetDevicePermission(userID, deviceID string, perms PermissionSet) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	// Verify user exists
	if _, ok := pm.users[userID]; !ok {
		return fmt.Errorf("user not found: %s", userID)
	}

	if perms == nil {
		// Remove entry → defaults to no-access
		_, err := pm.db.Exec(
			"DELETE FROM device_permissions WHERE user_id=? AND device_id=?",
			userID, deviceID)
		if err != nil {
			return fmt.Errorf("remove device permission: %w", err)
		}
		if _, ok := pm.perms[userID]; ok {
			delete(pm.perms[userID], deviceID)
		}
		return nil
	}

	// Upsert
	_, err := pm.db.Exec(
		`INSERT INTO device_permissions
		 (user_id, device_id, can_view_screen, can_control_screen, can_exec, can_upload, can_download, can_tunnel, can_install, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(user_id, device_id) DO UPDATE SET
		 can_view_screen=excluded.can_view_screen,
		 can_control_screen=excluded.can_control_screen,
		 can_exec=excluded.can_exec,
		 can_upload=excluded.can_upload,
		 can_download=excluded.can_download,
		 can_tunnel=excluded.can_tunnel,
		 can_install=excluded.can_install,
		 updated_at=excluded.updated_at`,
		userID, deviceID,
		boolToInt(perms[PermissionScreenView]),
		boolToInt(perms[PermissionScreenControl]),
		boolToInt(perms[PermissionExec]),
		boolToInt(perms[PermissionFileUpload]),
		boolToInt(perms[PermissionFileDownload]),
		boolToInt(perms[PermissionTunnelAccess]),
		boolToInt(perms[PermissionAppInstall]),
		time.Now().Format("2006-01-02 15:04:05"))
	if err != nil {
		return fmt.Errorf("save device permission: %w", err)
	}

	// Update cache
	if pm.perms[userID] == nil {
		pm.perms[userID] = make(map[string]*DevicePermission)
	}
	pm.perms[userID][deviceID] = &DevicePermission{
		UserID:      userID,
		DeviceID:    deviceID,
		Permissions: perms.Clone(),
		UpdatedAt:   time.Now(),
	}

	return nil
}

// GetDevicePermission returns the permissions a user has for a specific device.
// Returns the explicit permission set if set, or default based on the user's role.
func (pm *PermissionManager) GetDevicePermission(userID, deviceID string) PermissionSet {
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	// Admin role has full access to everything
	if u, ok := pm.users[userID]; ok && u.Role == RoleAdmin {
		return TemplateFullControl.Clone()
	}

	// Check explicit permissions
	if userPerms, ok := pm.perms[userID]; ok {
		if dp, ok := userPerms[deviceID]; ok {
			return dp.Permissions.Clone()
		}
	}

	// Check if user has global permissions (stored with deviceID = "*")
	if userPerms, ok := pm.perms[userID]; ok {
		if dp, ok := userPerms["*"]; ok {
			return dp.Permissions.Clone()
		}
	}

	// Default: no access
	return NewPermissionSet(false)
}

// GetUserAllDevicePermissions returns all device permissions for a user.
func (pm *PermissionManager) GetUserAllDevicePermissions(userID string) []*DevicePermission {
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	var out []*DevicePermission
	if userPerms, ok := pm.perms[userID]; ok {
		for _, dp := range userPerms {
			out = append(out, dp)
		}
	}
	return out
}

// GetDeviceAllPermissions returns all user permissions for a specific device.
func (pm *PermissionManager) GetDeviceAllPermissions(deviceID string) []*DevicePermission {
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	var out []*DevicePermission
	for _, userPerms := range pm.perms {
		if dp, ok := userPerms[deviceID]; ok {
			out = append(out, dp)
		}
	}
	return out
}

// Can checks if a user has a specific permission for a device.
// This is the primary authorization check used by all subsystems.
func (pm *PermissionManager) Can(userID, deviceID, permission string) bool {
	perms := pm.GetDevicePermission(userID, deviceID)
	return perms.Has(permission)
}

// CanUserAccessDevice checks if a user has ANY access to a device.
func (pm *PermissionManager) CanUserAccessDevice(userID, deviceID string) bool {
	perms := pm.GetDevicePermission(userID, deviceID)
	for _, p := range AllPermissions {
		if perms.Has(p) {
			return true
		}
	}
	return false
}

// ListAccessibleDevices returns all device IDs that a user has at least one permission for.
// Returns nil for admin (meaning "all devices"). Returns empty slice (not nil) for users with no access.
func (pm *PermissionManager) ListAccessibleDevices(userID string) []string {
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	// Admin can access everything (returned as nil → caller treats as "all")
	if u, ok := pm.users[userID]; ok && u.Role == RoleAdmin {
		return nil // nil means "all devices"
	}

	devices := make([]string, 0)
	seen := make(map[string]bool)
	if userPerms, ok := pm.perms[userID]; ok {
		for deviceID, dp := range userPerms {
			if deviceID == "*" {
				continue // skip global
			}
			for _, p := range AllPermissions {
				if dp.Permissions.Has(p) && !seen[deviceID] {
					devices = append(devices, deviceID)
					seen[deviceID] = true
					break
				}
			}
		}
	}
	return devices
}

// ── Permission Templates ──

// CreateTemplate creates a new permission template.
func (pm *PermissionManager) CreateTemplate(name string, perms PermissionSet) (*PermissionTemplate, error) {
	if name == "" {
		return nil, fmt.Errorf("template name cannot be empty")
	}

	_, err := pm.db.Exec(
		`INSERT INTO permission_templates
		 (name, can_view_screen, can_control_screen, can_exec, can_upload, can_download, can_tunnel, can_install)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		name,
		boolToInt(perms[PermissionScreenView]),
		boolToInt(perms[PermissionScreenControl]),
		boolToInt(perms[PermissionExec]),
		boolToInt(perms[PermissionFileUpload]),
		boolToInt(perms[PermissionFileDownload]),
		boolToInt(perms[PermissionTunnelAccess]),
		boolToInt(perms[PermissionAppInstall]))
	if err != nil {
		return nil, fmt.Errorf("save template: %w", err)
	}

	return &PermissionTemplate{
		Name:        name,
		Permissions: perms.Clone(),
	}, nil
}

// ListTemplates returns all permission templates.
func (pm *PermissionManager) ListTemplates() ([]*PermissionTemplate, error) {
	rows, err := pm.db.Query(
		"SELECT id, name, can_view_screen, can_control_screen, can_exec, can_upload, can_download, can_tunnel, can_install FROM permission_templates")
	if err != nil {
		return nil, fmt.Errorf("list templates: %w", err)
	}
	defer rows.Close()

	var out []*PermissionTemplate
	for rows.Next() {
		var t PermissionTemplate
		var vs, cs, ex, up, dl, tn, ins int
		if err := rows.Scan(&t.ID, &t.Name, &vs, &cs, &ex, &up, &dl, &tn, &ins); err != nil {
			continue
		}
		t.Permissions = PermissionSet{
			PermissionScreenView:    intToBool(vs),
			PermissionScreenControl: intToBool(cs),
			PermissionExec:          intToBool(ex),
			PermissionFileUpload:    intToBool(up),
			PermissionFileDownload:  intToBool(dl),
			PermissionTunnelAccess:  intToBool(tn),
			PermissionAppInstall:    intToBool(ins),
		}
		out = append(out, &t)
	}
	return out, nil
}

// DeleteTemplate removes a permission template.
func (pm *PermissionManager) DeleteTemplate(name string) error {
	result, err := pm.db.Exec("DELETE FROM permission_templates WHERE name=?", name)
	if err != nil {
		return fmt.Errorf("delete template: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("template '%s' not found", name)
	}
	return nil
}

// ── Helpers ──

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func intToBool(i int) bool {
	return i == 1
}
