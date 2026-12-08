package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/omega-vps/nexus/internal/auth"
)

type r04PrincipalStore struct{}

func (r04PrincipalStore) PrincipalFor(token string) (auth.Principal, bool) {
	switch token {
	case "fixture-admin":
		return auth.Principal{Label: "fixture-owner", Role: auth.RoleAdmin}, true
	case "fixture-member":
		return auth.Principal{Label: "fixture-member", Role: auth.RoleMember}, true
	case "fixture-guest":
		return auth.Principal{Label: "fixture-guest", Role: auth.RoleGuest}, true
	default:
		return auth.Principal{}, false
	}
}
func (s r04PrincipalStore) UserFor(token string) (string, bool) {
	p, ok := s.PrincipalFor(token)
	return p.Label, ok
}
func (s r04PrincipalStore) Verify(token string) bool { _, ok := s.PrincipalFor(token); return ok }

func TestAdministrativeAPIAuthorizationProperty(t *testing.T) {
	m := New()
	m.SetAuthTokens(r04PrincipalStore{})
	for _, token := range []string{"fixture-admin", "fixture-member", "fixture-guest", "invalid"} {
		for _, path := range []string{"/api/users", "/api/users/id", "/api/permissions/id", "/api/policies/commands", "/api/invites/create", "/api/connect/code", "/api/security/token/rotate", "/api/cluster/exec", "/api/deploy"} {
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
				called := false
				handler := m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					called = true
					p, ok := auth.PrincipalFromContext(r.Context())
					want, _ := (r04PrincipalStore{}).PrincipalFor(token)
					if !ok || p != want || r.Context().Value(auth.ContextKeyUser) != p.Label || r.Context().Value(ContextKeyUser) != p.Label {
						t.Error("authentication identity was not preserved across context APIs")
					}
					w.WriteHeader(http.StatusNoContent)
				}))
				r := httptest.NewRequest(method, path, nil)
				r.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				want := http.StatusNoContent
				if token == "invalid" {
					want = http.StatusUnauthorized
				} else if token != "fixture-admin" && (path != "/api/deploy" || method != http.MethodGet) {
					want = http.StatusForbidden
				}
				if w.Code != want || called != (want == http.StatusNoContent) {
					t.Fatalf("%s %s principal=%s status=%d want=%d reached=%v", method, path, token, w.Code, want, called)
				}
			}
		}
	}
}

func TestNodeExecUsesTypedPrincipalProperty(t *testing.T) {
	m := New()
	m.SetAuthTokens(r04PrincipalStore{})
	enforcer := auth.NewCommandEnforcer()
	for _, token := range []string{"fixture-member", "fixture-guest"} {
		handler := m.Auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := auth.PrincipalFromContext(r.Context())
			if !ok || p.Role == auth.RoleAdmin {
				t.Error("ordinary session acquired an admin principal")
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if enforcer.AuthorizeCommand(p.Role, "fixture-node", "rm -rf /fixture-forbidden") == nil {
				t.Error("ordinary session bypassed command policy")
			}
			w.WriteHeader(http.StatusForbidden)
		}))
		r := httptest.NewRequest(http.MethodPost, "/api/nodes/exec", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("node exec principal status=%d", w.Code)
		}
	}
}

type r04PeerLimiter struct{ counts map[string]int }

func (l *r04PeerLimiter) Allow(key string) bool { l.counts[key]++; return l.counts[key] <= 3 }

func TestForwardedHeadersCannotResetRateLimitProperty(t *testing.T) {
	m := New()
	limiter := &r04PeerLimiter{counts: map[string]int{}}
	m.SetRateLimiter(limiter)
	handler := m.RateLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for i := 0; i < 128; i++ {
		r := httptest.NewRequest(http.MethodGet, "/api/nodes", nil)
		r.RemoteAddr = fmt.Sprintf("192.0.2.12:%d", 10000+i)
		r.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i))
		r.Header.Set("X-Real-IP", fmt.Sprintf("203.0.113.%d", i))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		want := http.StatusTooManyRequests
		if i < 3 {
			want = http.StatusNoContent
		}
		if w.Code != want {
			t.Fatalf("request %d status=%d want=%d", i, w.Code, want)
		}
	}
	if len(limiter.counts) != 1 {
		t.Fatal("forwarding headers or source ports changed throttle ownership")
	}
}

func TestDefaultCORSDoesNotExposeCredentialsCrossOrigin(t *testing.T) {
	m := New()
	handler := m.CORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, origin := range []string{"https://attacker.example", "https://nexus.example.attacker.example", "null"} {
		r := httptest.NewRequest(http.MethodGet, "https://nexus.example/setup", nil)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("untrusted origin received credentialed access")
		}
	}
	r := httptest.NewRequest(http.MethodGet, "https://nexus.example/api/nodes", nil)
	r.Header.Set("Origin", "https://nexus.example")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatal("same-origin API was rejected")
	}
}
