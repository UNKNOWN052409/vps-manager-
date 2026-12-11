package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/omega-vps/nexus/cmd/server/middleware"
	"github.com/omega-vps/nexus/internal/auth"
)

type session25Fixture struct {
	a      *auth.Authenticator
	users  *auth.PermissionManager
	tokens *authTokenStore
	h      http.Handler
	dbPath string
}

func newSession25Fixture(t *testing.T) *session25Fixture {
	t.Helper()
	f := &session25Fixture{dbPath: filepath.Join(t.TempDir(), "auth.db")}
	var err error
	f.a, err = auth.NewAuthenticator(f.dbPath, "session25")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.a.Close() })
	f.users, err = auth.NewPermissionManager(f.a.DB())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.users.CreateUser("admin", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	f.tokens = newAuthTokenStore("session25-bootstrap")
	f.tokens.BindPrincipalLookup(func(token string) (auth.Principal, bool) {
		s, err := f.a.ValidateSession(token)
		if err != nil {
			return auth.Principal{}, false
		}
		u := f.users.GetUserByLabel(s.UserLabel)
		if u == nil || !u.Active {
			return auth.Principal{}, false
		}
		return auth.Principal{Label: u.Label, Role: u.Role}, true
	})
	mux := http.NewServeMux()
	registerSessionRoutes(mux, f.a, f.users, f.tokens)
	m := middleware.New()
	m.SetAuthTokens(f.tokens)
	f.h = m.Auth(mux)
	return f
}

func session25Request(h http.Handler, method, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/auth/session", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func session25Mint(t *testing.T, f *session25Fixture, body string) map[string]any {
	t.Helper()
	w := session25Request(f.h, http.MethodPost, f.tokens.Current(), body)
	if w.Code != http.StatusOK {
		t.Fatalf("mint status=%d body=%s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("credential response is cacheable")
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	token, _ := out["token"].(string)
	raw, err := hex.DecodeString(token)
	if err != nil || len(raw) != 32 {
		t.Fatal("session must have 256 random bits")
	}
	return out
}

func TestSession25ProvisionAndStoredRole(t *testing.T) {
	f := newSession25Fixture(t)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	for _, role := range []string{auth.RoleGuest, auth.RoleMember} {
		out := session25Mint(t, f, `{"label":"new-`+role+`","role":"`+role+`","ttl":"1h"}`)
		token := out["token"].(string)
		if out["role"] != role {
			t.Fatalf("role=%v", out["role"])
		}
		s, err := f.a.ValidateSession(token)
		if err != nil || s.UserLabel != "new-"+role {
			t.Fatalf("persisted principal: %v %v", s, err)
		}
		if d := time.Until(s.ExpiresAt); d < 59*time.Minute || d > time.Hour {
			t.Fatalf("ttl=%v", d)
		}
		u := f.users.GetUserByLabel(s.UserLabel)
		for _, permission := range auth.AllPermissions {
			if f.users.Can(u.ID, "cell-test", permission) {
				t.Fatalf("unexpected device grant: %s", permission)
			}
		}
		if _, _, ok := f.a.DeviceIdentity(token); ok || f.a.AuthorizeDevice(token, "cell-test", "default", true) {
			t.Fatal("session became a device credential")
		}
		w := session25Request(f.h, http.MethodPost, token, `{"label":"escalated","role":"admin"}`)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s mint status=%d", role, w.Code)
		}
		if strings.Contains(logs.String(), token) {
			t.Fatal("session credential leaked to logs")
		}
	}
	out := session25Mint(t, f, `{"label":"safe-default"}`)
	if out["role"] != auth.RoleGuest {
		t.Fatalf("new user default=%v", out["role"])
	}
	out = session25Mint(t, f, `{"label":"new-member"}`)
	if out["role"] != auth.RoleMember {
		t.Fatalf("existing role lost: %v", out["role"])
	}
	for _, body := range []string{`{"label":"new-guest","role":"admin"}`, `{"label":"new-member","role":"guest"}`, `{"label":"unprovisioned-admin","role":"admin"}`} {
		w := session25Request(f.h, http.MethodPost, f.tokens.Current(), body)
		if w.Code != http.StatusConflict {
			t.Fatalf("role conflict status=%d body=%s", w.Code, w.Body.String())
		}
	}
	if u := f.users.GetUserByLabel("new-guest"); u.Role != auth.RoleGuest {
		t.Fatal("existing role changed")
	}
	if f.users.GetUserByLabel("unprovisioned-admin") != nil {
		t.Fatal("new administrator provisioned")
	}
	// The existing /api/users contract can explicitly provision administrators.
	if _, err := f.users.CreateUser("operator", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	adminOut := session25Mint(t, f, `{"label":"operator","role":"admin"}`)
	w := session25Request(f.h, http.MethodPost, adminOut["token"].(string), `{"label":"delegated","role":"member"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("active admin session status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestSession44FractionalTTLResponsePrecision(t *testing.T) {
	f := newSession25Fixture(t)
	out := session25Mint(t, f, `{"label":"fractional-precision","ttl":"1.9s"}`)
	created, err := time.Parse(time.RFC3339Nano, out["created_at"].(string))
	if err != nil {
		t.Fatalf("created_at: %v", err)
	}
	expires, err := time.Parse(time.RFC3339Nano, out["expires_at"].(string))
	if err != nil {
		t.Fatalf("expires_at: %v", err)
	}
	if got := expires.Sub(created); got != 1900*time.Millisecond {
		t.Fatalf("fractional ttl response delta=%v, want 1.9s", got)
	}
	if created.Nanosecond() == 0 && expires.Nanosecond() == 0 {
		t.Fatal("response timestamps lost sub-second precision")
	}
}

func TestSession25ValidationHasNoSideEffects(t *testing.T) {
	f := newSession25Fixture(t)
	cases := []string{
		`{}`, `null`, `[]`, `{"label":true}`, `{"label":" "}`, `{"label":" x"}`, `{"label":"x\n"}`,
		`{"label":"x","role":"owner"}`, `{"label":"x","ttl":"nope"}`, `{"label":"x","ttl":"0s"}`,
		`{"label":"x","ttl":"-1s"}`, `{"label":"x","ttl":"1ms"}`, `{"label":"x","ttl":"24h1s"}`,
		`{"label":"x","extra":true}`, `{"label":"x"}{}`, `{"label":"x"} trailing`,
		`{"label":"` + strings.Repeat("x", 101) + `"}`, `{"label":"` + strings.Repeat("x", 5000) + `"}`,
	}
	for i, body := range cases {
		w := session25Request(f.h, http.MethodPost, f.tokens.Current(), body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("case %d status=%d body=%s", i, w.Code, w.Body.String())
		}
	}
	var count int
	if err := f.a.DB().QueryRow("SELECT COUNT(*) FROM sessions").Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid input created sessions: %d %v", count, err)
	}
	if len(f.users.ListUsers()) != 1 {
		t.Fatal("invalid input provisioned users")
	}
	w := session25Request(f.h, http.MethodGet, f.tokens.Current(), "")
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "POST" {
		t.Fatalf("method contract=%d %v", w.Code, w.Header())
	}
	r := httptest.NewRequest(http.MethodPost, "/api/auth/session", strings.NewReader(`{"label":"x"}`))
	r.Header.Set("Authorization", "Bearer "+f.tokens.Current())
	r.Header.Set("Content-Type", "text/plain")
	w = httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("media type status=%d", w.Code)
	}
}

func TestSession25AuthenticationAndCredentialBoundaries(t *testing.T) {
	f := newSession25Fixture(t)
	device, err := f.a.IssueDeviceCredential("session25-device", "default", auth.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"", "invalid", device} {
		w := session25Request(f.h, http.MethodPost, token, `{"label":"blocked","role":"admin"}`)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("untrusted credential status=%d", w.Code)
		}
	}
	// Neither cookies, URL parameters, nor a forged principal bypass bearer auth.
	direct := newSessionHandler(f.a, f.users, f.tokens)
	r := httptest.NewRequest(http.MethodPost, "/api/auth/session?token="+f.tokens.Current(), strings.NewReader(`{"label":"blocked"}`))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: "session_token", Value: f.tokens.Current()})
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Label: "admin", Role: auth.RoleAdmin}))
	w := httptest.NewRecorder()
	direct.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("forged auth status=%d", w.Code)
	}
	admin := session25Mint(t, f, `{"label":"admin"}`)["token"].(string)
	f.a.Logout(admin)
	w = session25Request(f.h, http.MethodPost, admin, `{"label":"blocked"}`)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked admin status=%d", w.Code)
	}
	if f.users.GetUserByLabel("blocked") != nil {
		t.Fatal("unauthorized request created user")
	}
}

func TestSession25PersistenceExpiryAndRevocation(t *testing.T) {
	f := newSession25Fixture(t)
	first := session25Mint(t, f, `{"label":"persistent","role":"member","ttl":"24h"}`)["token"].(string)
	reopened, err := auth.NewAuthenticator(f.dbPath, "reopened")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err := reopened.ValidateSession(first); err != nil {
		t.Fatalf("session not persistent: %v", err)
	}
	reopened.Logout(first)
	if _, err := f.a.ValidateSession(first); err == nil {
		t.Fatal("other connection revocation ignored")
	}
	second := session25Mint(t, f, `{"label":"persistent","ttl":"1s"}`)["token"].(string)
	if _, err := f.a.DB().Exec("UPDATE sessions SET expires_at='2000-01-01 00:00:00' WHERE token=?", second); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.ValidateSession(second); err == nil {
		t.Fatal("expired session accepted")
	}
	third := session25Mint(t, f, `{"label":"persistent"}`)["token"].(string)
	if err := f.users.DeleteUser(f.users.GetUserByLabel("persistent").ID); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.ValidateSession(third); err == nil {
		t.Fatal("deleted user's session retained")
	}
	w := session25Request(f.h, http.MethodPost, f.tokens.Current(), `{"label":"persistent","role":"member"}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("inactive user reprovisioned: %d", w.Code)
	}
}

func TestSession25PersistenceFailureReturnsNoCredential(t *testing.T) {
	f := newSession25Fixture(t)
	if _, err := f.a.DB().Exec(`CREATE TRIGGER session25_fail BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT,'sensitive SQL failure'); END`); err != nil {
		t.Fatal(err)
	}
	w := session25Request(f.h, http.MethodPost, f.tokens.Current(), `{"label":"uncredentialed","role":"member"}`)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("insert failure status=%d", w.Code)
	}
	if strings.Contains(w.Body.String(), "token") || strings.Contains(w.Body.String(), "sensitive") {
		t.Fatal("failed insert exposed credential or database detail")
	}
	var count int
	if err := f.a.DB().QueryRow("SELECT COUNT(*) FROM sessions").Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed mint left credential: %d %v", count, err)
	}
	u := f.users.GetUserByLabel("uncredentialed")
	if u == nil || u.Role != auth.RoleMember || f.users.Can(u.ID, "cell-test", auth.PermissionExec) {
		t.Fatal("failed mint changed provisioning defaults")
	}
}

func TestSession25PersistChecksLiveTargetAndIssuer(t *testing.T) {
	f := newSession25Fixture(t)
	member := session25Mint(t, f, `{"label":"target","role":"member"}`)
	admin := session25Mint(t, f, `{"label":"admin"}`)["token"].(string)
	f.a.Logout(admin)
	s := auth.Session{Token: strings.Repeat("a", 64), UserLabel: "target", CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	r := httptest.NewRequest(http.MethodPost, "/api/auth/session", nil)
	status, err := persistAPISession(r, f.a.DB(), s, auth.RoleMember, admin, f.tokens.Current())
	if err == nil || status != http.StatusUnauthorized {
		t.Fatalf("revocation between authorization and insert: %d %v", status, err)
	}
	// Change durable state behind the permission cache to exercise the insert guard.
	if _, err := f.a.DB().Exec("UPDATE users SET active=0 WHERE label='target'"); err != nil {
		t.Fatal(err)
	}
	status, err = persistAPISession(r, f.a.DB(), s, auth.RoleMember, f.tokens.Current(), f.tokens.Current())
	if err == nil || status != http.StatusConflict {
		t.Fatalf("inactive durable target: %d %v", status, err)
	}
	if _, err := f.a.DB().Exec("UPDATE users SET active=1,role='guest' WHERE label='target'"); err != nil {
		t.Fatal(err)
	}
	status, err = persistAPISession(r, f.a.DB(), s, auth.RoleMember, f.tokens.Current(), f.tokens.Current())
	if err == nil || status != http.StatusConflict {
		t.Fatalf("durable role mismatch: %d %v", status, err)
	}
	if _, err := f.a.ValidateSession(s.Token); err == nil {
		t.Fatal("guard failure left session")
	}
	if member["role"] != "member" {
		t.Fatal("fixture failed")
	}
}
