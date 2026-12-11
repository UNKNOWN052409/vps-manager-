package lifecycle

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/workload"
	"github.com/omega-vps/protocol"
)

// lifecycleStackFixture wires real fleet.Manager + workload.Manager + lifecycle.Manager.
type lifecycleStackFixture struct {
	Fleet *fleet.Manager
	Reg   *fleet.ConnRegistry
	WL    *workload.Manager
	LM    *Manager
}

func newLifecycleStackFixture(t *testing.T) *lifecycleStackFixture {
	t.Helper()

	tmp := t.TempDir()
	fm, err := fleet.NewManager(filepath.Join(tmp, "fleet.db"))
	if err != nil {
		t.Fatalf("fleet.NewManager: %v", err)
	}
	t.Cleanup(func() { fm.Stop() })

	reg := fleet.NewConnRegistry(32)
	wl, err := workload.NewManager(filepath.Join(tmp, "workloads.db"), reg, fm)
	if err != nil {
		t.Fatalf("workload.NewManager: %v", err)
	}
	t.Cleanup(func() { wl.Close() })

	return &lifecycleStackFixture{
		Fleet: fm,
		Reg:   reg,
		WL:    wl,
		LM:    NewManager(fm, reg, wl),
	}
}

// registerCellWS registers a test WebSocket cell that validates commands
// using protocol.ValidateCommand — the same validation the real sentry
// calls before execution. Success:true means "params passed validation."
// The test cell does not execute commands (no sentry binary running).
func (s *lifecycleStackFixture) registerCellWS(t *testing.T, nodeID string) {
	t.Helper()

	up := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			_, msg, err := c.ReadMessage()
			if err != nil {
				return
			}
			var env protocol.Envelope
			if json.Unmarshal(msg, &env) != nil {
				continue
			}
			var cmd protocol.Command
			if json.Unmarshal(env.Data, &cmd) != nil {
				continue
			}
			// Validate using the same function the real sentry uses
			valErr := protocol.ValidateCommand(cmd)
			res := protocol.CommandResultFromValidation(cmd, valErr)
			_ = c.WriteJSON(protocol.MarshalResult(res))
		}
	}))
	t.Cleanup(srv.Close)

	u := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(u, nil)
	if err != nil {
		t.Fatalf("dial cell %s: %v", nodeID, err)
	}
	t.Cleanup(func() { conn.Close() })

	if !s.Reg.Register(nodeID, conn) {
		t.Fatalf("register cell %s", nodeID)
	}
	go pumpCellResults(nodeID, conn, s.Reg)
}

func pumpCellResults(nodeID string, conn *websocket.Conn, reg *fleet.ConnRegistry) {
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var env protocol.Envelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		if env.Type != protocol.TypeResult {
			continue
		}
		var res protocol.CommandResult
		if json.Unmarshal(env.Data, &res) != nil {
			continue
		}
		// Bind replies to the registered node and the socket that read them.
		reg.DeliverResultFrom(nodeID, conn, res)
	}
}

func seedWorkload(t *testing.T, wl *workload.Manager, nodeID string, spec protocol.WorkloadSpec) {
	t.Helper()
	if spec.NodeID == "" {
		spec.NodeID = nodeID
	}
	if spec.Status == "" {
		spec.Status = protocol.WorkloadRunning
	}
	if err := wl.RegisterWorkload(&spec); err != nil {
		t.Fatalf("RegisterWorkload: %v", err)
	}
}

// newLifecycleTestStack is an alias for newLifecycleStackFixture.
// Both names work; tests were written before the rename.
func newLifecycleTestStack(t *testing.T) *lifecycleStackFixture {
	return newLifecycleStackFixture(t)
}
