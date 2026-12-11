package fleet

import (
	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/quick"
	"time"
)

func resultOriginPair(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	peers := make(chan *websocket.Conn, 1)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			peers <- c
		}
	}))
	t.Cleanup(server.Close)
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	peer := <-peers
	t.Cleanup(func() { _ = client.Close(); _ = peer.Close() })
	return client, peer
}

func readDispatched(t *testing.T, peer *websocket.Conn) {
	t.Helper()
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := peer.ReadMessage(); err != nil {
		t.Fatalf("production dispatch: %v", err)
	}
}

func awaitOriginResult(t *testing.T, ch <-chan protocol.CommandResult) protocol.CommandResult {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(2 * time.Second):
		t.Fatal("missing terminal result")
		return protocol.CommandResult{}
	}
}

func TestResultOriginProductionDispatchRejectsCrossNodeAndAnonymous(t *testing.T) {
	conn, peer := resultOriginPair(t)
	other, _ := resultOriginPair(t)
	r := NewConnRegistry(2)
	if !r.Register("target", conn) || !r.Register("other", other) {
		t.Fatal("register")
	}
	ch := r.SendCommandMultiplexed("target", protocol.Command{CmdID: "origin", Action: "exec"})
	readDispatched(t, peer)
	result := protocol.CommandResult{CmdID: "origin", Success: true, Output: "measured-result"}
	if r.DeliverResult(result) || r.DeliverResultFrom("other", other, result) || r.DeliverResultFrom("target", other, result) || r.DeliverResultFrom("other", conn, result) {
		t.Fatal("spoof completed target request")
	}
	if r.PendingCount() != 1 {
		t.Fatal("rejection consumed target waiter")
	}
	if !r.DeliverResultFrom("target", conn, result) || r.DeliverResultFrom("target", conn, result) {
		t.Fatal("expected exactly one authenticated completion")
	}
	if got := awaitOriginResult(t, ch); !got.Success || got.Output != "measured-result" {
		t.Fatalf("result=%+v", got)
	}
}

func TestResultOriginReplacementAtCapacityCancelsOnlyOldSocket(t *testing.T) {
	old, oldPeer := resultOriginPair(t)
	current, currentPeer := resultOriginPair(t)
	r := NewConnRegistry(1)
	if !r.Register("target", old) {
		t.Fatal("register old")
	}
	oldCh := r.SendCommandMultiplexed("target", protocol.Command{CmdID: "old", Action: "exec"})
	readDispatched(t, oldPeer)
	if !r.Register("target", current) {
		t.Fatal("replacement blocked at capacity")
	}
	if got := awaitOriginResult(t, oldCh); got.Success {
		t.Fatal("replacement fabricated success")
	}
	r.Unregister(old)
	r.Unregister(old)
	if r.Count() != 1 {
		t.Fatalf("retired socket changed count: %d", r.Count())
	}
	ch := r.SendCommandMultiplexed("target", protocol.Command{CmdID: "current", Action: "exec"})
	readDispatched(t, currentPeer)
	result := protocol.CommandResult{CmdID: "current", Success: true}
	if r.DeliverResultFrom("target", old, result) || !r.DeliverResultFrom("target", current, result) {
		t.Fatal("current connection contract failed")
	}
	if !awaitOriginResult(t, ch).Success {
		t.Fatal("current command failed")
	}
	r.Unregister(current)
	r.Unregister(current)
	if r.Count() != 0 {
		t.Fatal("duplicate unregister made count negative")
	}
}

func TestResultOriginDuplicateIDCannotStealWaiter(t *testing.T) {
	conn, peer := resultOriginPair(t)
	r := NewConnRegistry(1)
	r.Register("target", conn)
	first := r.SendCommandMultiplexed("target", protocol.Command{CmdID: "same", Action: "exec"})
	readDispatched(t, peer)
	second := r.SendCommandMultiplexed("target", protocol.Command{CmdID: "same", Action: "exec"})
	if awaitOriginResult(t, second).Success || r.PendingCount() != 1 {
		t.Fatal("duplicate displaced pending request")
	}
	if !r.DeliverResultFrom("target", conn, protocol.CommandResult{CmdID: "same", Success: true}) || !awaitOriginResult(t, first).Success {
		t.Fatal("original waiter lost")
	}
}

func TestResultOriginDisconnectedWaiterGetsFailure(t *testing.T) {
	conn, peer := resultOriginPair(t)
	r := NewConnRegistry(1)
	r.Register("target", conn)
	ch := r.SendCommandMultiplexed("target", protocol.Command{CmdID: "disconnect", Action: "exec"})
	readDispatched(t, peer)
	r.Unregister(conn)
	if awaitOriginResult(t, ch).Success || r.PendingCount() != 0 {
		t.Fatal("disconnected request did not fail")
	}
	if r.DeliverResultFrom("target", conn, protocol.CommandResult{CmdID: "disconnect", Success: true}) {
		t.Fatal("stale disconnect completed request")
	}
}

func TestResultOriginPropertyRequiresAllBindings(t *testing.T) {
	property := func(wrongNode, wrongConn, stale, anonymous bool) bool {
		r := NewConnRegistry(0)
		target, other, current := &websocket.Conn{}, &websocket.Conn{}, &websocket.Conn{}
		targetEntry := &ConnEntry{NodeID: "target", Conn: target}
		otherEntry := &ConnEntry{NodeID: "other", Conn: other}
		r.byID["target"], r.byConn[target] = targetEntry, targetEntry
		r.byID["other"], r.byConn[other] = otherEntry, otherEntry
		if stale {
			entry := &ConnEntry{NodeID: "target", Conn: current}
			delete(r.byConn, target)
			r.byID["target"], r.byConn[current] = entry, entry
		}
		ch := make(chan protocol.CommandResult, 1)
		r.pending["cmd"] = &pendingResult{ch: ch, cmdID: "cmd", nodeID: "target", conn: target, action: "turbo_fetch"}
		node, conn := "target", target
		if wrongNode {
			node = "other"
		}
		if wrongConn {
			conn = other
		}
		result := protocol.CommandResult{CmdID: "cmd", Success: true}
		got := false
		if anonymous {
			got = r.DeliverResult(result)
		} else {
			got = r.DeliverResultFrom(node, conn, result)
		}
		want := !wrongNode && !wrongConn && !stale && !anonymous
		if got != want {
			return false
		}
		select {
		case res := <-ch:
			return want && res.Success && r.PendingCount() == 0
		default:
			return !want && r.PendingCount() == 1
		}
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

func TestPendingIdentityGuardPreservesNewDispatch(t *testing.T) {
	r := NewConnRegistry(0)
	old := &pendingResult{cmdID: "same", ch: make(chan protocol.CommandResult, 1)}
	current := &pendingResult{cmdID: "same", ch: make(chan protocol.CommandResult, 1)}
	r.pending["same"] = current
	if r.finishPending(old, protocol.CommandResult{CmdID: "same", Success: false}) || r.pending["same"] != current {
		t.Fatal("late timeout/write error removed new dispatch")
	}
}
