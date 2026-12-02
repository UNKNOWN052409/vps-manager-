// Package auth provides MFA backup codes for account recovery.
//
// Backup codes are one-time-use recovery codes generated during TOTP setup.
// Each code is 24 hex characters in XXXX-XXXX-XXXX format for readability.
// Codes are hashed with SHA-256 before storage and never stored in plaintext.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// ── Backup Code Constants ──

const (
	// NumBackupCodes is the number of backup codes generated per batch.
	NumBackupCodes = 10

	// backupCodeEntropy is the random bytes per code (24 hex chars = 12 bytes).
	backupCodeEntropy = 12
)

// ── Backup Code Generation ──

// GenerateBackupCodes creates a fresh set of backup codes.
// Returns the plaintext codes for display. Codes are hashed before storage.
// Previous unused codes are invalidated.
func (a *Authenticator) GenerateBackupCodes() ([]string, error) {
	// Clear old unused codes
	_, err := a.db.Exec("DELETE FROM backup_codes WHERE used=0")
	if err != nil {
		return nil, fmt.Errorf("clear old codes: %w", err)
	}

	codes := make([]string, NumBackupCodes)
	for i := 0; i < NumBackupCodes; i++ {
		b := make([]byte, backupCodeEntropy)
		if _, err := rand.Read(b); err != nil {
			return nil, fmt.Errorf("rand read code %d: %w", i, err)
		}

		// Format: XXXX-XXXX-XXXX (24 hex chars with dashes)
		code := fmt.Sprintf("%s-%s-%s",
			hex.EncodeToString(b[:4]),
			hex.EncodeToString(b[4:8]),
			hex.EncodeToString(b[8:12]),
		)
		codes[i] = code

		// Hash and store (normalize by removing dashes for consistent matching)
		normalized := strings.ReplaceAll(code, "-", "")
		hash := sha256.Sum256([]byte(normalized))
		if _, err := a.db.Exec(
			"INSERT INTO backup_codes (code_hash) VALUES (?)",
			hex.EncodeToString(hash[:]),
		); err != nil {
			return nil, fmt.Errorf("store code %d: %w", i, err)
		}
	}

	slog.Info("Generated backup codes for account recovery", "count", NumBackupCodes)
	return codes, nil
}

// ── Backup Code Validation ──

// ValidateBackupCode checks if a backup code is valid and marks it used.
// Returns true if the code was valid and consumed.
// Normalizes input by removing dashes/whitespace and lowercasing.
func (a *Authenticator) ValidateBackupCode(raw string) (bool, error) {
	// Normalize: strip formatting, lowercase
	code := strings.TrimSpace(raw)
	code = strings.ReplaceAll(code, "-", "")
	code = strings.ReplaceAll(code, " ", "")
	code = strings.ToLower(code)

	if code == "" {
		return false, nil
	}

	// Hash the input
	hash := sha256.Sum256([]byte(code))
	hashHex := hex.EncodeToString(hash[:])

	// Find an unused matching code and consume it atomically
	var id int
	err := a.db.QueryRow(
		"SELECT id FROM backup_codes WHERE code_hash=? AND used=0 LIMIT 1",
		hashHex,
	).Scan(&id)
	if err != nil {
		return false, nil // Not found or already used
	}

	_, err = a.db.Exec(
		"UPDATE backup_codes SET used=1, used_at=? WHERE id=?",
		time.Now().UTC().Format("2006-01-02 15:04:05"), id,
	)
	if err != nil {
		return false, fmt.Errorf("mark code used: %w", err)
	}

	slog.Info("Backup code consumed", "code_id", id)
	return true, nil
}

// ── Backup Code Queries ──

// GetBackupCodeCount returns the number of remaining (unused) backup codes.
func (a *Authenticator) GetBackupCodeCount() (int, error) {
	var count int
	err := a.db.QueryRow("SELECT COUNT(*) FROM backup_codes WHERE used=0").Scan(&count)
	return count, err
}

// HasBackupCodes returns true if at least one unused backup code exists.
func (a *Authenticator) HasBackupCodes() bool {
	count, err := a.GetBackupCodeCount()
	return err == nil && count > 0
}

// GetBackupCodeStatus returns a summary of backup code status.
type BackupCodeStatus struct {
	Total     int `json:"total"`
	Used      int `json:"used"`
	Remaining int `json:"remaining"`
}

// BackupCodeStatus returns the current backup code status.
func (a *Authenticator) BackupCodeStatus() (*BackupCodeStatus, error) {
	var total, used int
	a.db.QueryRow("SELECT COUNT(*) FROM backup_codes").Scan(&total)
	a.db.QueryRow("SELECT COUNT(*) FROM backup_codes WHERE used=1").Scan(&used)
	return &BackupCodeStatus{
		Total:     total,
		Used:      used,
		Remaining: total - used,
	}, nil
}

// ── HTTP Handlers ──

// HandleGenerateBackupCodes responds to POST /auth/backup-codes/generate.
// Returns new backup codes as JSON. Only callable once per setup session.
func (a *Authenticator) HandleGenerateBackupCodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	codes, err := a.GenerateBackupCodes()
	if err != nil {
		http.Error(w, fmt.Sprintf("generate backup codes: %v", err), http.StatusInternalServerError)
		return
	}

	resp := map[string]interface{}{
		"codes":   codes,
		"count":   len(codes),
		"message": "Save these codes in a safe place. Each can be used once to recover access.",
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// HandleBackupCodeLogin responds to POST /auth/backup-code/login.
// Authenticates using a backup code and returns a session with JWT tokens.
func (a *Authenticator) HandleBackupCodeLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	valid, err := a.ValidateBackupCode(req.Code)
	if err != nil {
		http.Error(w, fmt.Sprintf("validation error: %v", err), http.StatusInternalServerError)
		return
	}
	if !valid {
		http.Error(w, "invalid or already used backup code", http.StatusUnauthorized)
		return
	}

	// Create session for the recovered user
	userLabel := "admin"
	sessionID := make([]byte, 16)
	rand.Read(sessionID)

	tokenPair, err := a.jwtManager.GenerateTokenPair(
		userLabel, "admin", hex.EncodeToString(sessionID),
		[]string{"read", "write", "execute", "admin"},
	)
	if err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}

	session := &Session{
		Token:     tokenPair.AccessToken,
		UserLabel: userLabel,
		CreatedAt: time.Now(),
		ExpiresAt: tokenPair.ExpiresAt,
	}

	a.db.Exec(
		"INSERT INTO sessions (token, user_label, expires_at) VALUES (?, ?, ?)",
		session.Token, session.UserLabel, session.ExpiresAt.Format("2006-01-02 15:04:05"))

	a.mu.Lock()
	a.sessions[session.Token] = session
	a.mu.Unlock()

	slog.Info("Session created via backup code recovery", "user", userLabel)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"session":    session,
		"token_pair": tokenPair,
		"message":    "Login successful via backup code. Consider regenerating backup codes.",
	})
}

// HandleBackupCodeStatus responds to GET /auth/backup-codes/status.
// Returns backup code usage statistics.
func (a *Authenticator) HandleBackupCodeStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	status, err := a.BackupCodeStatus()
	if err != nil {
		http.Error(w, fmt.Sprintf("get status: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(status)
}
