package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/audit"
	"github.com/omega-vps/nexus/internal/auth"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// No production bootstrap helper is needed to prepare the replay fixture.
// Existing history must never become an empty ledger after a failed load.
func TestSignedInviteReplayLedgerFailureProperty(t *testing.T) {
	usedMu.Lock()
	oldLedger := usedInvites
	usedInvites = make(map[string]int64)
	usedMu.Unlock()
	defer func() { usedMu.Lock(); usedInvites = oldLedger; usedMu.Unlock() }()
	path := filepath.Join(t.TempDir(), "used_invites.json")
	for _, content := range []string{"", "null", "[]", "{broken", `{"old":0}`} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		loadUsedInvites(path)
		if err := markInviteUsed(path, "new-uid"); err == nil {
			t.Fatal("unavailable replay ledger accepted a new redemption")
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != content {
			t.Fatal("invalid history was overwritten")
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	loadUsedInvites(path)
	if err := markInviteUsed(path, "missing-history"); err == nil {
		t.Fatal("missing replay history accepted a new redemption")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("missing history was silently recreated")
	}
	if err := os.WriteFile(path, []byte(`{"old-uid":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	loadUsedInvites(path)
	if err := markInviteUsed(path, "old-uid"); err == nil {
		t.Fatal("restored history permitted a replay")
	}
	if err := markInviteUsed(path, "fresh-uid"); err != nil {
		t.Fatalf("valid restored history rejected a new invite: %v", err)
	}
	var disk map[string]int64
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &disk) != nil || disk["old-uid"] == 0 || disk["fresh-uid"] == 0 {
		t.Fatal("ledger commit lost redeemed UIDs")
	}
}

func TestTLSConfigurationFailureDoesNotDowngradeProperty(t *testing.T) {
	for _, mode := range []string{"missing-explicit", "incomplete-explicit", "corrupt-cached", "missing-ca", "corrupt-ca"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TLS_CERT_PATH", "")
			t.Setenv("TLS_KEY_PATH", "")
			t.Setenv("NEXUS_MTLS_CA", "")
			switch mode {
			case "missing-explicit":
				t.Setenv("TLS_CERT_PATH", filepath.Join(dir, "absent-cert"))
				t.Setenv("TLS_KEY_PATH", filepath.Join(dir, "absent-key"))
				if conf := ensureNexusTLS(dir); conf != nil {
					t.Fatal("invalid explicit certificates fell back to another TLS identity")
				}
			case "incomplete-explicit":
				t.Setenv("TLS_CERT_PATH", filepath.Join(dir, "absent-cert"))
				if conf := ensureNexusTLS(dir); conf != nil {
					t.Fatal("incomplete explicit TLS identity was ignored")
				}
			case "corrupt-cached":
				cert, key := filepath.Join(dir, "nexus-cert.pem"), filepath.Join(dir, "nexus-key.pem")
				before := []byte("fixture-damaged-credential")
				if err := os.WriteFile(cert, before, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(key, before, 0600); err != nil {
					t.Fatal(err)
				}
				if conf := ensureNexusTLS(dir); conf != nil {
					t.Fatal("damaged cached TLS identity was silently replaced")
				}
				for _, path := range []string{cert, key} {
					after, err := os.ReadFile(path)
					if err != nil || !bytes.Equal(after, before) {
						t.Fatal("existing TLS credential was overwritten")
					}
				}
			case "missing-ca", "corrupt-ca":
				ca := filepath.Join(dir, "client-ca.pem")
				if mode == "corrupt-ca" {
					if err := os.WriteFile(ca, []byte("invalid fixture CA"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if conf := finalizeTLS(&tls.Config{MinVersion: tls.VersionTLS12}, ca); conf != nil {
					t.Fatal("requested client certificate validation silently became TLS-only")
				}
			}
		})
	}
}

func TestMicroResultSourceOwnershipProperty(t *testing.T) {
	hub := newMicroHub()
	for i := 0; i < 128; i++ {
		nodeID, cmdID := fmt.Sprintf("fixture-node-%d", i), fmt.Sprintf("fixture-command-%d", i)
		result := hub.enqueue(nodeID, cmdID, "fixture")
		if cmd := hub.poll(nodeID); cmd == nil || cmd.CmdID != cmdID {
			t.Fatal("fixture poll failed")
		}
		forged := protocol.CommandResult{CmdID: cmdID, Success: true, Output: "forged"}
		if hub.deliver("foreign-node", forged) {
			t.Fatal("a different device completed another device's command")
		}
		select {
		case <-result:
			t.Fatal("forged result reached the command caller")
		default:
		}
		real := protocol.CommandResult{CmdID: cmdID, Success: true, Output: "owned"}
		if !hub.deliver(nodeID, real) {
			t.Fatal("owner could not complete its command")
		}
		select {
		case got := <-result:
			if got.Output != "owned" {
				t.Fatal("result changed owner")
			}
		default:
			t.Fatal("owned result was not delivered")
		}
		if hub.deliver(nodeID, real) {
			t.Fatal("completed command accepted a duplicate result")
		}
	}
}

// Exercise the actual socket entrypoint without command executors or OS
// processes. Old serveWS routes list_mesh and other frames before authentication.
func TestAnonymousWebSocketPrivilegedFramesProperty(t *testing.T) {
	manager, err := fleet.NewManager(filepath.Join(t.TempDir(), "fleet.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Stop()
	logger, err := audit.NewLogger("")
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	registry := fleet.NewConnRegistry(16)
	var handlers sync.WaitGroup
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		serveWS(w, r, manager, registry, nil, "fixture-shared-bearer", nil, nil, nil, nil, logger, nil, nil, nil, newTerminalSessions(), newTerminalSessions())
	}))
	defer func() { server.Close(); handlers.Wait() }()
	frames := []protocol.Envelope{
		protocol.NewEnvelope(protocol.TypeCommand, protocol.Command{CmdID: "fixture-anon", Action: "list_mesh"}),
		protocol.NewEnvelope(protocol.TypeCommand, protocol.Command{CmdID: "fixture-anon-terminal", Action: "terminal_open", Params: map[string]string{"target": "fixture-node", "session_id": "fixture-session"}}),
		protocol.NewEnvelope(protocol.TypeResult, protocol.CommandResult{CmdID: "fixture-foreign", Success: true}),
		protocol.NewEnvelope(protocol.TypeShutdown, protocol.Shutdown{NodeID: "foreign-node"}),
		protocol.NewEnvelope(protocol.TypeStateEvent, protocol.StateEvent{NodeID: "foreign-node"}),
	}
	for index, frame := range frames {
		conn, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		if response != nil {
			response.Body.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if err := conn.WriteJSON(frame); err != nil {
			conn.Close()
			t.Fatal(err)
		}
		var reply protocol.Envelope
		err = conn.ReadJSON(&reply)
		conn.Close()
		if err != nil {
			if netErr, ok := err.(interface{ Timeout() bool }); ok && netErr.Timeout() {
				t.Fatalf("frame %d was left active without authentication", index)
			}
		} else if reply.Type != "error" {
			t.Fatalf("anonymous frame %d reached privileged processing (reply type %s)", index, reply.Type)
		}
	}
	if registry.Count() != 0 {
		t.Fatal("anonymous socket registered a device")
	}
}

func TestTypedSessionPrincipalIsNotClusterAdministrator(t *testing.T) {
	store := newAuthTokenStore("fixture-cluster-bearer")
	store.BindLookup(func(token string) (string, bool) { return "fixture-member", token == "fixture-session" })
	store.BindPrincipalLookup(func(token string) (auth.Principal, bool) {
		return auth.Principal{Label: "fixture-member", Role: auth.RoleMember}, token == "fixture-session"
	})
	if store.IsAdmin("fixture-session") || !store.IsAdmin("fixture-cluster-bearer") {
		t.Fatal("browser session and cluster administrator were not distinguished")
	}
}

// This integration contract intentionally fails by assertion until fleet exposes
// source-aware delivery; otherwise the fail-closed WS adapter drops all results.
func TestWebSocketRegistryResultSourceOwnershipProperty(t *testing.T) {
	registry := fleet.NewConnRegistry(8)
	source, ok := interface{}(registry).(interface {
		DeliverResultFrom(string, *websocket.Conn, protocol.CommandResult) bool
	})
	if !ok {
		t.Fatal("fleet registry lacks source-aware result delivery; WS result integration is not ready")
	}
	newPair := func() (*websocket.Conn, *websocket.Conn) {
		accepted := make(chan *websocket.Conn, 1)
		release := make(chan struct{})
		fixtureUpgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := fixtureUpgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			accepted <- conn
			<-release
			conn.Close()
		}))
		client, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		if response != nil {
			response.Body.Close()
		}
		if err != nil {
			close(release)
			server.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { close(release); client.Close(); server.Close() })
		select {
		case conn := <-accepted:
			return conn, client
		case <-time.After(2 * time.Second):
			t.Fatal("fixture socket not accepted")
			return nil, nil
		}
	}
	owned, client := newPair()
	foreign, _ := newPair()
	if !registry.Register("fixture-owner", owned) || !registry.Register("fixture-foreign", foreign) {
		t.Fatal("fixture registration failed")
	}
	defer registry.Unregister(owned)
	defer registry.Unregister(foreign)
	for i := 0; i < 32; i++ {
		id := fmt.Sprintf("fixture-result-%d", i)
		result := registry.SendCommandMultiplexed("fixture-owner", protocol.Command{CmdID: id, Action: "fixture"})
		client.SetReadDeadline(time.Now().Add(2 * time.Second))
		var command protocol.Envelope
		if err := client.ReadJSON(&command); err != nil || command.Type != protocol.TypeCommand {
			t.Fatal("fixture command not sent")
		}
		forged := protocol.CommandResult{CmdID: id, Success: true, Output: "foreign"}
		if source.DeliverResultFrom("fixture-foreign", foreign, forged) || source.DeliverResultFrom("fixture-owner", foreign, forged) {
			t.Fatal("foreign identity/connection completed an owned command")
		}
		select {
		case <-result:
			t.Fatal("forged result reached caller")
		default:
		}
		real := protocol.CommandResult{CmdID: id, Success: true, Output: "owned"}
		if !source.DeliverResultFrom("fixture-owner", owned, real) {
			t.Fatal("owner result rejected")
		}
		select {
		case got := <-result:
			if got.Output != "owned" {
				t.Fatal("result ownership lost")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("owner result was not delivered")
		}
	}
}
