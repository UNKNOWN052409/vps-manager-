package auth

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestAuthMiddleware_AllowsValidSession(t *testing.T) {
	a, err := NewAuthenticator(filepath.Join(t.TempDir(), "mw.db"), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	secret, _, err := a.SetupTOTP("admin")
	if err != nil {
		t.Fatal(err)
	}
	code, err := GenerateTOTP(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sess, err := a.Login(code)
	if err != nil {
		t.Fatal(err)
	}

	called := false
	h := a.AuthMiddleware(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/vnc", nil)
	req.AddCookie(&http.Cookie{Name: "session_token", Value: sess.Token})
	rr := httptest.NewRecorder()
	h(rr, req)
	if !called || rr.Code != http.StatusOK {
		// Bearer fallback path
		req2 := httptest.NewRequest(http.MethodGet, "/vnc", nil)
		req2.Header.Set("Authorization", "Bearer "+sess.Token)
		rr2 := httptest.NewRecorder()
		called = false
		h(rr2, req2)
		if !called || rr2.Code != http.StatusOK {
			t.Fatalf("expected middleware to allow valid session; cookie code=%d bearer code=%d", rr.Code, rr2.Code)
		}
	}
}

func TestAuthMiddleware_RejectsMissing(t *testing.T) {
	a, err := NewAuthenticator(filepath.Join(t.TempDir(), "mw2.db"), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	h := a.AuthMiddleware(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("should not call next")
	})
	rr := httptest.NewRecorder()
	h(rr, httptest.NewRequest(http.MethodGet, "/vnc", nil))
	if rr.Code == http.StatusOK {
		t.Fatal("expected redirect/deny without session")
	}
}
