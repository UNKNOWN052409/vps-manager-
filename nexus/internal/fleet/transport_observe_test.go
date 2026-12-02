package fleet_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/adaptivetransport"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// transportAdapter wraps *adaptivetransport.Engine to satisfy fleet.TransportObserver.
// This avoids Go type system limitations with named string types.
type transportAdapter struct {
	eng    *adaptivetransport.Engine
	coreID string
}

func (a *transportAdapter) ObserveTransfer(from, to string, pathType string, rtt time.Duration, bytes int, ok bool) {
	a.eng.ObserveTransfer(from, to, adaptivetransport.PathType(pathType), rtt, bytes, ok)
}


// TestSendCommandMultiplexed_ObservesWSSuccess proves LOOP 6 residual:
// exec command results feed Adaptive Transport via ConnRegistry.SetTransport.
func TestSendCommandMultiplexed_ObservesWSSuccess(t *testing.T) {
	up := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	cellSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			res := protocol.CommandResult{
				CmdID:   cmd.CmdID,
				Success: cmd.Action == "exec",
				Output:  "hello-from-cell",
			}
			if cmd.Action != "exec" {
				res.Output = "unknown action"
			}
			_ = c.WriteJSON(protocol.MarshalResult(res))
		}
	}))
	t.Cleanup(cellSrv.Close)

	wsURL := "ws" + strings.TrimPrefix(cellSrv.URL, "http")
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial cell: %v", err)
	}
	t.Cleanup(func() { _ = wsConn.Close() })

	reg := fleet.NewConnRegistry(8)
	if !reg.Register("cell-exec", wsConn) {
		t.Fatal("register failed")
	}
	eng := adaptivetransport.New()
	reg.SetTransport(&transportAdapter{eng: eng, coreID: "core-exec"}, "core-exec")

	// Read loop delivers results (same pattern as turbo dial fallback test).
	go func() {
		for {
			_, data, err := wsConn.ReadMessage()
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
			reg.DeliverResult(res)
		}
	}()

	cmd := protocol.Command{CmdID: "exec-obs-1", Action: "exec", Params: map[string]string{"cmd": "echo hi"}}
	select {
	case res := <-reg.SendCommandMultiplexed("cell-exec", cmd):
		if !res.Success {
			t.Fatalf("exec failed: %s", res.Output)
		}
		if res.Output != "hello-from-cell" {
			t.Fatalf("output=%q", res.Output)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for exec result")
	}

	plan, err := eng.RecommendDial("core-exec", "cell-exec")
	if err != nil {
		t.Fatalf("RecommendDial: %v", err)
	}
	if !plan.Measured {
		t.Fatal("expected measured plan after successful exec observe")
	}
	if plan.PathType != adaptivetransport.PathWebSocket {
		t.Fatalf("PathType=%s want websocket", plan.PathType)
	}
	recs := eng.AllPathsTo("core-exec", "cell-exec")
	if len(recs) == 0 {
		t.Fatal("expected path samples after observe")
	}
	saw := false
	for _, r := range recs {
		if r != nil && r.PathType == adaptivetransport.PathWebSocket && r.Samples > 0 {
			saw = true
		}
	}
	if !saw {
		t.Fatalf("expected websocket samples, got %+v", recs)
	}
}

// TestSendCommandMultiplexed_ObservesOfflineFailure proves offline commands
// still train Adaptive Transport (failure sample).
func TestSendCommandMultiplexed_ObservesOfflineFailure(t *testing.T) {
	reg := fleet.NewConnRegistry(4)
	eng := adaptivetransport.New()
	reg.SetTransport(&transportAdapter{eng: eng, coreID: "core-off"}, "core-off")

	cmd := protocol.Command{CmdID: "off-1", Action: "exec"}
	res := <-reg.SendCommandMultiplexed("cell-missing", cmd)
	if res.Success {
		t.Fatal("expected offline failure")
	}

	recs := eng.AllPathsTo("core-off", "cell-missing")
	if len(recs) == 0 {
		t.Fatal("expected observation on offline fail")
	}
	found := false
	for _, r := range recs {
		if r != nil && r.PathType == adaptivetransport.PathWebSocket && r.PacketLoss > 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected websocket failure sample, got %+v", recs)
	}
}

// TestSendCommandMultiplexed_SkipsTurboFetchDoubleCount ensures turbo_fetch
// does not add registry samples (turbo owns dial-path ObserveTransfer).
func TestSendCommandMultiplexed_SkipsTurboFetchDoubleCount(t *testing.T) {
	reg := fleet.NewConnRegistry(4)
	eng := adaptivetransport.New()
	reg.SetTransport(&transportAdapter{eng: eng, coreID: "core-turbo"}, "core-turbo")

	// Offline turbo_fetch must not observe.
	cmd := protocol.Command{CmdID: "tf-1", Action: "turbo_fetch"}
	res := <-reg.SendCommandMultiplexed("cell-missing", cmd)
	if res.Success {
		t.Fatal("expected offline failure")
	}
	if recs := eng.AllPathsTo("core-turbo", "cell-missing"); len(recs) != 0 {
		t.Fatalf("turbo_fetch must not add registry samples, got %+v", recs)
	}

	// Control: same offline path with exec must observe.
	cmd2 := protocol.Command{CmdID: "ex-1", Action: "exec"}
	_ = <-reg.SendCommandMultiplexed("cell-missing", cmd2)
	if recs := eng.AllPathsTo("core-turbo", "cell-missing"); len(recs) == 0 {
		t.Fatal("exec offline should observe")
	}
}
