package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/omega-vps/nexus/internal/auth"
)

func TestAuthTokenStoreBindsLegacyTokenToAdmin(t *testing.T) {
	store := newAuthTokenStore("legacy-token")
	user, ok := store.UserFor("legacy-token")
	if !ok {
		t.Fatal("legacy token was not accepted")
	}
	if user != auth.RoleAdmin {
		t.Fatalf("legacy token user = %q, want %q", user, auth.RoleAdmin)
	}
}

func TestAuthTokenStoreBindsLookupTokenToUser(t *testing.T) {
	store := newAuthTokenStore("legacy-token")
	store.BindLookup(func(token string) (string, bool) {
		if token == "member-session" {
			return "alice", true
		}
		return "", false
	})
	user, ok := store.UserFor("member-session")
	if !ok {
		t.Fatal("lookup token was not accepted")
	}
	if user != "alice" {
		t.Fatalf("lookup token user = %q, want alice", user)
	}
	if store.Verify("missing") {
		t.Fatal("unknown token was accepted")
	}
}

func TestAPIAuthMiddlewareSetsContextUserFromBearer(t *testing.T) {
	old := authTokens
	authTokens = newAuthTokenStore("admin-token")
	authTokens.BindLookup(func(token string) (string, bool) {
		if token == "guest-session" {
			return "guest-one", true
		}
		return "", false
	})
	defer func() { authTokens = old }()

	var got string
	h := apiAuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = r.Context().Value(auth.ContextKeyUser).(string)
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/protected", nil)
	req.Header.Set("Authorization", "Bearer guest-session")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d; body=%s", rr.Code, http.StatusNoContent, rr.Body.String())
	}
	if got != "guest-one" {
		t.Fatalf("context user = %q, want guest-one", got)
	}
}
