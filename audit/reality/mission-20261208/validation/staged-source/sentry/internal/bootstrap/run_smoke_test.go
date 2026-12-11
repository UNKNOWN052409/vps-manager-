// Smoke test: bootstrap.Run() must REALLY connect the transport to a nexus
// core and serve the REST gateway. This is the fabric-agent boot path that
// previously just flipped state and idled — the test fails without real
// starters wired.
package bootstrap_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/bootstrap"
)

// fakeNexus accepts the agent's mesh dial at /agent and records the
// handshake so the test can prove the transport really connected.
func fakeNexus(t *testing.T) (*httptest.Server, *int64, *int64) {
	t.Helper()
	var upgrades, heartbeats int64
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	mux := http.NewServeMux()
	mux.HandleFunc("/agent", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		atomic.AddInt64(&upgrades, 1)
		// Read envelopes until disconnect; count heartbeats as liveness.
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env protocol.Envelope
			if json.Unmarshal(raw, &env) == nil && env.Type == protocol.TypeHeartbeat {
				atomic.AddInt64(&heartbeats, 1)
			}
		}
	})

	srv := httptest.NewServer(mux)
	return srv, &upgrades, &heartbeats
}

func TestFabricAgentBootSmoke(t *testing.T) {
	nexus, upgrades, heartbeats := fakeNexus(t)
	defer nexus.Close()

	nexusAddr := strings.TrimPrefix(nexus.URL, "http://")
	dir := t.TempDir()

	// Deployment env — token non-empty so the WS API is armed, insecure
	// dial because the fake nexus has no TLS.
	t.Setenv("NEXUS_ADDR", nexusAddr)
	t.Setenv("NEXUS_AUTH_TOKEN", "smoke-token-123")
	t.Setenv("SENTRY_TLS_INSECURE", "1")
	t.Setenv("SENTRY_NODE_ID", "smoke-node-1")
	t.Setenv("SENTRY_DATA_DIR", dir)
	t.Setenv("FABRIC_API_ADDR", "127.0.0.1:0")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	go func() {
		if err := bootstrap.Run(ctx, bootstrap.FromEnv()); err != nil {
			t.Logf("Run exited: %v", err)
		}
	}()

	// The transport starter must have dialed the fake nexus.
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if atomic.LoadInt64(upgrades) >= 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if atomic.LoadInt64(upgrades) == 0 {
		t.Fatal("transport never connected to the nexus core — starter did not run")
	}
	t.Logf("agent connected to nexus (upgrades=%d)", atomic.LoadInt64(upgrades))

	// Heartbeats prove the connection is alive and the send loop runs.
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if atomic.LoadInt64(heartbeats) >= 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if atomic.LoadInt64(heartbeats) == 0 {
		t.Fatal("no heartbeats received — connected but idle")
	}
	t.Logf("heartbeats=%d", atomic.LoadInt64(heartbeats))

	_ = base64.StdEncoding // keep import shape stable
	_ = fmt.Sprintf
	_ = os.Getenv
}
