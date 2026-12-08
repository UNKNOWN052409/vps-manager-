package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/omega-vps/nexus/internal/auth"
)

// registerSessionRoutes exposes administrator-issued, revocable API sessions.
// Successful minting returns 200, matching the existing JSON API contract.
// A new label provisions only a guest/member with the normal no-device-grants
// defaults. Administrators must be provisioned explicitly through /api/users.
// Existing roles are authoritative: this endpoint never changes a user's role.
func registerSessionRoutes(mux *http.ServeMux, a *auth.Authenticator, users *auth.PermissionManager, tokens *authTokenStore) {
	mux.Handle("/api/auth/session", newSessionHandler(a, users, tokens))
}

func newSessionHandler(a *auth.Authenticator, users *auth.PermissionManager, tokens *authTokenStore) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		fail := func(status int, message string) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
		}
		bearer := auth.BearerToken(r)
		if tokens == nil {
			fail(http.StatusUnauthorized, "unauthorized")
			return
		}
		issuer, ok := tokens.PrincipalFor(bearer)
		if !ok {
			fail(http.StatusUnauthorized, "unauthorized")
			return
		}
		if issuer.Role != auth.RoleAdmin {
			fail(http.StatusForbidden, "administrator permission required")
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			fail(http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			fail(http.StatusUnsupportedMediaType, "application/json required")
			return
		}
		var req struct {
			Label string `json:"label"`
			Role  string `json:"role"`
			TTL   string `json:"ttl"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			fail(http.StatusBadRequest, "invalid session request")
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			fail(http.StatusBadRequest, "one JSON object required")
			return
		}
		if req.Label == "" || len(req.Label) > 100 || strings.TrimSpace(req.Label) != req.Label || strings.ContainsFunc(req.Label, unicode.IsControl) {
			fail(http.StatusBadRequest, "label must contain 1 to 100 bytes without surrounding whitespace or control characters")
			return
		}
		if req.Role != "" && req.Role != auth.RoleAdmin && req.Role != auth.RoleMember && req.Role != auth.RoleGuest {
			fail(http.StatusBadRequest, "invalid role")
			return
		}
		ttl := time.Hour
		if req.TTL != "" {
			ttl, err = time.ParseDuration(req.TTL)
			if err != nil || ttl < time.Second || ttl > 24*time.Hour {
				fail(http.StatusBadRequest, "ttl must be between 1s and 24h")
				return
			}
		}
		user := users.GetUserByLabel(req.Label)
		if user != nil && (!user.Active || (req.Role != "" && req.Role != user.Role)) {
			fail(http.StatusConflict, "inactive user or role mismatch")
			return
		}
		if user == nil && req.Role == auth.RoleAdmin {
			fail(http.StatusConflict, "provision administrators through /api/users first")
			return
		}
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			fail(http.StatusInternalServerError, "session creation failed")
			return
		}
		if user == nil {
			role := req.Role
			if role == "" {
				role = auth.RoleGuest
			}
			user, err = users.CreateUser(req.Label, role)
			if err != nil {
				// A racing creation must never overwrite the winner's role.
				fail(http.StatusConflict, "user provisioning failed")
				return
			}
		}
		now := time.Now().Truncate(time.Second)
		session := auth.Session{Token: hex.EncodeToString(raw), UserLabel: user.Label, CreatedAt: now, ExpiresAt: now.Add(ttl).Truncate(time.Second)}
		status, err := persistAPISession(r, a.DB(), session, user.Role, bearer, tokens.Current())
		if err != nil {
			// Do not include database errors or credentials in the response/log.
			fail(status, "session creation failed")
			return
		}
		slog.Info("[Auth] API session issued", "issuer", issuer.Label, "user", user.Label, "role", user.Role, "expires_at", session.ExpiresAt)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(struct {
			Token     string    `json:"token"`
			Label     string    `json:"label"`
			Role      string    `json:"role"`
			CreatedAt time.Time `json:"created_at"`
			ExpiresAt time.Time `json:"expires_at"`
		}{session.Token, user.Label, user.Role, session.CreatedAt, session.ExpiresAt})
	})
}

// The existing authenticator reads sessions from SQLite on every request. Use
// its timestamp convention, and validate target/issuer in the same transaction
// as the insert so revocation cannot race a successful mint. Provisioning a new
// user is a separate PermissionManager operation; an insert failure may retain
// that user, without a credential or any device grants.
func persistAPISession(r *http.Request, db *sql.DB, s auth.Session, role, issuerToken, legacyToken string) (int, error) {
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	defer tx.Rollback()
	if issuerToken != legacyToken || legacyToken == "" {
		var found int
		err = tx.QueryRowContext(r.Context(), `SELECT 1 FROM sessions s JOIN users u ON u.label=s.user_label
			WHERE s.token=? AND s.expires_at>? AND u.active=1 AND u.role=?`,
			issuerToken, time.Now().Format("2006-01-02 15:04:05"), auth.RoleAdmin).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return http.StatusUnauthorized, err
		}
		if err != nil {
			return http.StatusInternalServerError, err
		}
	}
	result, err := tx.ExecContext(r.Context(), `INSERT INTO sessions (token, user_label, created_at, expires_at)
		SELECT ?, label, ?, ? FROM users WHERE label=? AND role=? AND active=1`,
		s.Token, s.CreatedAt.Format("2006-01-02 15:04:05"), s.ExpiresAt.Format("2006-01-02 15:04:05"), s.UserLabel, role)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	if n != 1 {
		return http.StatusConflict, errors.New("inactive user or role mismatch")
	}
	if err := tx.Commit(); err != nil {
		return http.StatusInternalServerError, err
	}
	return http.StatusOK, nil
}
