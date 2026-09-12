package session

import (
	"context"
	"testing"
	"time"
)

func TestNewManager(t *testing.T) {
	m := NewManager()
	if m == nil {
		t.Fatal("expected non-nil manager")
	}
}

func TestManager_CreateAndGet(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	sess := &Session{
		ID:          "test-sess-1",
		Type:        TypeCLI,
		PrincipalID: "user-1",
		ExpiresAt:   time.Now().Add(1 * time.Hour),
	}

	err := m.Create(ctx, sess)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	got, err := m.Get("test-sess-1")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got.ID != sess.ID {
		t.Errorf("expected session ID %q, got %q", sess.ID, got.ID)
	}
	if got.State != StateActive {
		t.Errorf("expected state Active, got %v", got.State)
	}
}

func TestManager_CreateWithSecurityContext(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	sess := &Session{
		Type:        TypeAPI,
		PrincipalID: "admin",
		SecurityCtx: &SecurityContext{
			PrincipalID:  "admin",
			Roles:        []string{"admin"},
			Capabilities: []string{"*:*"},
		},
	}

	err := m.Create(ctx, sess)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if sess.ID == "" {
		t.Error("expected auto-generated session ID")
	}
	if sess.SecurityCtx == nil {
		t.Fatal("expected security context to be preserved")
	}
	if len(sess.SecurityCtx.Roles) != 1 || sess.SecurityCtx.Roles[0] != "admin" {
		t.Errorf("expected roles [admin], got %v", sess.SecurityCtx.Roles)
	}
}

func TestManager_GetNonExistent(t *testing.T) {
	m := NewManager()
	_, err := m.Get("nonexistent")
	if err == nil {
		t.Error("expected error for non-existent session")
	}
}

func TestManager_Close(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	sess := &Session{ID: "close-me", Type: TypeCLI, PrincipalID: "user-1"}
	m.Create(ctx, sess)

	err := m.Close("close-me")
	if err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	_, err = m.Get("close-me")
	if err == nil {
		t.Error("expected error after closing session")
	}

	// Close non-existent
	err = m.Close("nonexistent")
	if err == nil {
		t.Error("expected error closing non-existent session")
	}
}

func TestManager_PauseAndResume(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	sess := &Session{ID: "pause-me", Type: TypeCLI, PrincipalID: "user-1"}
	m.Create(ctx, sess)

	err := m.Pause("pause-me")
	if err != nil {
		t.Fatalf("Pause failed: %v", err)
	}

	s, _ := m.Get("pause-me")
	if s.State != StatePaused {
		t.Errorf("expected StatePaused, got %v", s.State)
	}

	err = m.Resume("pause-me")
	if err != nil {
		t.Fatalf("Resume failed: %v", err)
	}

	s, _ = m.Get("pause-me")
	if s.State != StateActive {
		t.Errorf("expected StateActive after resume, got %v", s.State)
	}
}

func TestManager_Touch(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	sess := &Session{ID: "touch-me", Type: TypeCLI, PrincipalID: "user-1"}
	m.Create(ctx, sess)

	before := sess.LastActive
	time.Sleep(10 * time.Millisecond)

	err := m.Touch("touch-me")
	if err != nil {
		t.Fatalf("Touch failed: %v", err)
	}

	s, _ := m.Get("touch-me")
	if !s.LastActive.After(before) {
		t.Error("expected LastActive to be updated after Touch")
	}
}

func TestManager_List(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	m.Create(ctx, &Session{ID: "s1", Type: TypeCLI, PrincipalID: "user-1"})
	m.Create(ctx, &Session{ID: "s2", Type: TypeAPI, PrincipalID: "user-1"})
	m.Create(ctx, &Session{ID: "s3", Type: TypeCLI, PrincipalID: "user-2"})

	// List all
	all, _ := m.List(Filter{})
	if len(all) != 3 {
		t.Errorf("expected 3 sessions, got %d", len(all))
	}

	// Filter by principal
	user1Sessions, _ := m.List(Filter{PrincipalID: "user-1"})
	if len(user1Sessions) != 2 {
		t.Errorf("expected 2 sessions for user-1, got %d", len(user1Sessions))
	}

	// Filter by type
	cliSessions, _ := m.List(Filter{Type: TypeCLI})
	if len(cliSessions) != 2 {
		t.Errorf("expected 2 CLI sessions, got %d", len(cliSessions))
	}
}

func TestManager_Count(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	if m.Count() != 0 {
		t.Errorf("expected count 0, got %d", m.Count())
	}

	m.Create(ctx, &Session{ID: "count-1", Type: TypeCLI, PrincipalID: "user-1"})
	if m.Count() != 1 {
		t.Errorf("expected count 1, got %d", m.Count())
	}
}

func TestManager_ExpiredSession(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	sess := &Session{
		ID:        "expired-sess",
		Type:      TypeCLI,
		PrincipalID: "user-1",
		ExpiresAt: time.Now().Add(-1 * time.Second), // already expired
	}
	m.Create(ctx, sess)

	// Create sets CreatedAt to now, but ExpiresAt should still be in the past
	// The get function checks expiry after loading
	_, err := m.Get("expired-sess")
	if err == nil {
		t.Error("expected error for expired session")
	}
}

func TestManager_ValidateAccess(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	sess := &Session{
		ID:          "access-check",
		Type:        TypeCLI,
		PrincipalID: "admin",
		SecurityCtx: &SecurityContext{
			PrincipalID:  "admin",
			Capabilities: []string{"*:*"},
		},
	}
	m.Create(ctx, sess)

	// With capability *:*, all access should be granted
	err := m.ValidateAccess("access-check", "exec", "bash")
	if err != nil {
		t.Errorf("expected access granted with *:* capability, got: %v", err)
	}

	// Without security context, should fail (no authz check configured)
	sess2 := &Session{ID: "no-cap", Type: TypeCLI, PrincipalID: "user-1"}
	m.Create(ctx, sess2)

	err = m.ValidateAccess("no-cap", "exec", "bash")
	if err == nil {
		t.Error("expected access denied when no security context and no authz check")
	}

	// Non-existent session
	err = m.ValidateAccess("nonexistent", "exec", "bash")
	if err == nil {
		t.Error("expected error for non-existent session")
	}
}

func TestManager_PurgeExpired(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	m.Create(ctx, &Session{ID: "keep", Type: TypeCLI, PrincipalID: "user-1"})

	// Manually add expired session directly (bypass Create which sets CreatedAt)
	m.mu.Lock()
	m.sessions["expired-1"] = &Session{
		ID:        "expired-1",
		ExpiresAt: time.Now().Add(-1 * time.Hour),
	}
	m.mu.Unlock()

	count, err := m.PurgeExpired()
	if err != nil {
		t.Fatalf("PurgeExpired failed: %v", err)
	}
	if count != 1 {
		t.Errorf("expected 1 expired session purged, got %d", count)
	}
}

func TestManager_OnEvent(t *testing.T) {
	m := NewManager()
	ctx := context.Background()

	events := make(chan string, 5)
	m.OnEvent(func(e Event) {
		events <- string(e.Type)
	})

	m.Create(ctx, &Session{ID: "event-test", Type: TypeCLI, PrincipalID: "user-1"})

	select {
	case eType := <-events:
		if eType != "created" {
			t.Errorf("expected 'created' event, got %q", eType)
		}
	case <-time.After(time.Second):
		t.Error("timed out waiting for event")
	}
}
