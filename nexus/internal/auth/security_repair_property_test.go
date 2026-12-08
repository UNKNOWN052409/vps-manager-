package auth

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newR04Authenticator(t *testing.T) *Authenticator {
	t.Helper()
	a, err := NewAuthenticator(filepath.Join(t.TempDir(), "auth.db"), "r04-fixture")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

func TestEnrollmentDisclosureRequiresAdministratorProperty(t *testing.T) {
	a := newR04Authenticator(t)
	before, err := a.GetActiveSecret()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/setup", "/qr"} {
		for i := 0; i < 16; i++ {
			r := httptest.NewRequest(http.MethodGet, path, nil)
			r.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i))
			r.AddCookie(&http.Cookie{Name: "session_token", Value: fmt.Sprintf("untrusted-%d", i)})
			w := httptest.NewRecorder()
			if path == "/setup" {
				a.HandleSetup(w, r)
			} else {
				a.HandleQR(w, r)
			}
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("anonymous %s status=%d", path, w.Code)
			}
			if strings.Contains(w.Body.String(), before) || w.Header().Get("Location") != "" {
				t.Fatal("enrollment credential disclosed")
			}
			after, err := a.GetActiveSecret()
			if err != nil || after != before {
				t.Fatal("anonymous request rotated enrollment")
			}
		}
	}
	a.SetEnrollmentAuthorizer(func(r *http.Request) bool { return BearerToken(r) == "fixture-admin" })
	for _, path := range []string{"/setup", "/qr"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer fixture-admin")
		w := httptest.NewRecorder()
		if path == "/setup" {
			a.HandleSetup(w, r)
		} else {
			a.HandleQR(w, r)
		}
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("authorized %s status=%d or cacheable", path, w.Code)
		}
		if w.Header().Get("Location") != "" || strings.Contains(w.Body.String(), "qrserver.com") {
			t.Fatal("enrollment sent to an external service")
		}
	}
	after, _ := a.GetActiveSecret()
	if before != after {
		t.Fatal("enrollment GET rotated an existing credential")
	}
}

func TestDeletedUserSessionRevocationProperty(t *testing.T) {
	a := newR04Authenticator(t)
	pm, err := NewPermissionManager(a.DB())
	if err != nil {
		t.Fatal(err)
	}
	for index, role := range []string{RoleAdmin, RoleMember, RoleGuest} {
		u, err := pm.CreateUser(fmt.Sprintf("fixture-user-%d", index), role)
		if err != nil {
			t.Fatal(err)
		}
		token := fmt.Sprintf("fixture-session-%d", index)
		expires := time.Now().Add(time.Hour).Format("2006-01-02 15:04:05")
		if _, err := a.DB().Exec("INSERT INTO sessions(token,user_label,expires_at) VALUES(?,?,?)", token, u.Label, expires); err != nil {
			t.Fatal(err)
		}
		// Prime the legacy cache, then mutate the returned session. Neither may
		// supersede the authoritative persisted session or survive deletion.
		original, err := a.ValidateSession(token)
		if err != nil {
			t.Fatal(err)
		}
		original.UserLabel = "attacker-changed"
		original.ExpiresAt = time.Now().Add(100 * time.Hour)
		again, err := a.ValidateSession(token)
		if err != nil || again.UserLabel != u.Label {
			t.Fatal("session result aliases authorization state")
		}
		snapshot := pm.GetUser(u.ID)
		snapshot.Role, snapshot.Active = RoleAdmin, false
		if current := pm.GetUser(u.ID); current == nil || !current.Active || current.Role != role {
			t.Fatal("user snapshot aliases permission state")
		}
		if err := pm.DeleteUser(u.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := a.ValidateSession(token); err == nil {
			t.Fatal("deleted user retained an authenticated session")
		}
		for _, permission := range AllPermissions {
			if pm.Can(u.ID, "fixture-node", permission) {
				t.Fatalf("deleted %s user retained permission %s", role, permission)
			}
		}
		if devices := pm.ListAccessibleDevices(u.ID); devices == nil || len(devices) != 0 {
			t.Fatal("deleted user retained all-device sentinel/access")
		}
	}
}

func TestBrowserInviteSessionFailureIsAtomicProperty(t *testing.T) {
	a := newR04Authenticator(t)
	if _, err := a.DB().Exec("CREATE TRIGGER reject_fixture_session BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT, 'fixture rejection'); END"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		invite, err := a.CreateInvite("fixture-admin", fmt.Sprintf("fixture-%d", i), time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		a.HandleInvite(w, httptest.NewRequest(http.MethodGet, "/invite/"+invite.Token, nil))
		if w.Code < 400 || len(w.Result().Cookies()) != 0 {
			t.Fatal("unpersisted invite session was issued")
		}
		var used, sessions int
		if err := a.DB().QueryRow("SELECT used FROM invites WHERE token=?", invite.Token).Scan(&used); err != nil {
			t.Fatal(err)
		}
		if err := a.DB().QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessions); err != nil {
			t.Fatal(err)
		}
		if used != 0 || sessions != 0 {
			t.Fatal("failed session insert consumed an invite")
		}
	}
}

func TestBrowserInviteSingleCommitProperty(t *testing.T) {
	a := newR04Authenticator(t)
	for wave := 0; wave < 8; wave++ {
		invite, err := a.CreateInvite("fixture-admin", "fixture", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		results := make(chan bool, 16)
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				s, err := a.RedeemInvite(invite.Token)
				results <- err == nil && s != nil
			}()
		}
		close(start)
		wg.Wait()
		close(results)
		successes := 0
		for ok := range results {
			if ok {
				successes++
			}
		}
		if successes != 1 {
			t.Fatalf("wave %d committed %d sessions for one invite", wave, successes)
		}
	}
}

func TestDeviceCredentialScopeAndPersistenceProperty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-auth.db")
	a, err := NewAuthenticator(path, "r04-fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if a != nil {
			a.Close()
		}
	}()
	for index, role := range []string{RoleGuest, RoleMember, RoleAdmin} {
		group := fmt.Sprintf("group-%d", index)
		token, err := a.IssueDeviceCredential(fmt.Sprintf("fixture-uid-%d", index), group, role)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.ValidateSession(token); err == nil {
			t.Fatal("device credential became a browser/admin session")
		}
		if a.AuthorizeDevice(token, "node-a", "wrong-group", true) || a.AuthorizeDevice(token, "node-a", "", false) {
			t.Fatal("unbound credential escaped its enrollment scope")
		}
		start := make(chan struct{})
		winners := make(chan string, 8)
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			id := fmt.Sprintf("node-%d-%d", index, i)
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if a.AuthorizeDevice(token, id, group, true) {
					winners <- id
				}
			}()
		}
		close(start)
		wg.Wait()
		close(winners)
		winner, count := "", 0
		for id := range winners {
			winner = id
			count++
		}
		if count != 1 {
			t.Fatalf("credential bound to %d nodes", count)
		}
		if a.AuthorizeDevice(token, "foreign-node", group, false) || !a.AuthorizeDevice(token, winner, group, false) {
			t.Fatal("node binding was not enforced")
		}
		var stored string
		if err := a.DB().QueryRow("SELECT credential_hash FROM device_credentials WHERE invite_uid=?", fmt.Sprintf("fixture-uid-%d", index)).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if stored == token || len(stored) != 64 {
			t.Fatal("credential stored without digest protection")
		}
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
		a, err = NewAuthenticator(path, "r04-fixture")
		if err != nil {
			t.Fatal(err)
		}
		if !a.AuthorizeDevice(token, winner, group, false) || a.AuthorizeDevice(token, "replacement", group, true) {
			t.Fatal("restart lost device ownership")
		}
	}
}

func TestClientIPIgnoresUntrustedForwardingProperty(t *testing.T) {
	for i := 0; i < 128; i++ {
		r := httptest.NewRequest(http.MethodPost, "/login", nil)
		r.RemoteAddr = fmt.Sprintf("192.0.2.4:%d", 10000+i)
		r.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d, 203.0.113.2", i))
		r.Header.Set("X-Real-IP", fmt.Sprintf("203.0.113.%d", i))
		if ipFromRequest(r) != "192.0.2.4" {
			t.Fatal("untrusted forwarding header changed throttle identity")
		}
	}
}

func TestEphemeralHMACSecretIsNotLogged(t *testing.T) {
	t.Setenv(EnvHMACSecret, "")
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	defer slog.SetDefault(previous)
	secret, err := getOrGenerateHMACSecret()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(output.Bytes(), []byte(hex.EncodeToString(secret))) || bytes.Contains(output.Bytes(), []byte(base64.StdEncoding.EncodeToString(secret))) || bytes.Contains(output.Bytes(), []byte("secret_hex")) {
		t.Fatal("generated signing key appeared in logs")
	}
}
