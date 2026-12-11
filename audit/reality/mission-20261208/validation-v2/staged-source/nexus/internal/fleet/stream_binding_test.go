package fleet

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/quick"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

func streamBindingPair(t *testing.T, binary bool) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	peers := make(chan *websocket.Conn, 1)
	upgrader := websocket.Upgrader{}
	dialer := websocket.Dialer{}
	if binary {
		upgrader.Subprotocols = []string{protocol.BinaryProtocolName}
		dialer.Subprotocols = []string{protocol.BinaryProtocolName}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			peers <- peer
		}
	}))
	t.Cleanup(server.Close)
	conn, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case peer := <-peers:
		t.Cleanup(func() { _ = conn.Close(); _ = peer.Close() })
		return conn, peer
	case <-time.After(3 * time.Second):
		_ = conn.Close()
		t.Fatal("missing stream binding peer")
		return nil, nil
	}
}

func streamBindingRead(t *testing.T, peer *websocket.Conn, binary bool) protocol.StreamFrame {
	t.Helper()
	_ = peer.SetReadDeadline(time.Now().Add(3 * time.Second))
	kind, raw, err := peer.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if (kind == websocket.BinaryMessage) != binary {
		t.Fatalf("binary=%v kind=%d", binary, kind)
	}
	var env protocol.Envelope
	if protocol.IsBinaryFrame(raw) {
		env, err = protocol.UnmarshalEnvBinary(raw)
	} else {
		err = json.Unmarshal(raw, &env)
	}
	if err != nil {
		t.Fatal(err)
	}
	if env.Type == protocol.TypeStreamData {
		id, payload, err := protocol.UnmarshalStreamDataBinary(env.Data)
		if err != nil {
			t.Fatal(err)
		}
		return protocol.StreamFrame{StreamID: id, Op: "data", DataB64: base64.StdEncoding.EncodeToString(payload)}
	}
	if env.Type != protocol.TypeStreamFrame {
		t.Fatalf("unexpected envelope %q", env.Type)
	}
	var frame protocol.StreamFrame
	if err := json.Unmarshal(env.Data, &frame); err != nil {
		t.Fatal(err)
	}
	return frame
}

func TestStreamBindingZeroOfflineAndOriginGuards(t *testing.T) {
	var empty *StreamBinding
	called := false
	apply := func() bool { called = true; return true }
	if empty.GuardFrom("target", &websocket.Conn{}, apply) || (&StreamBinding{}).GuardFrom("target", &websocket.Conn{}, apply) || called {
		t.Fatal("unbound source reached mutation")
	}
	if !errors.Is(empty.SendData("stream", nil), ErrStreamBindingRetired) || !errors.Is(empty.SendFrame(protocol.StreamFrame{}), ErrStreamBindingRetired) {
		t.Fatal("unbound outbound accepted")
	}
	reg := NewConnRegistry(0)
	if _, err := reg.BindStream("offline"); err == nil {
		t.Fatal("offline binding accepted")
	}
	conn, _ := streamBindingPair(t, false)
	other, _ := streamBindingPair(t, false)
	if !reg.Register("target", conn) || !reg.Register("other", other) {
		t.Fatal("register")
	}
	binding, err := reg.BindStream("target")
	if err != nil {
		t.Fatal(err)
	}
	if binding.GuardFrom("other", other, apply) || binding.GuardFrom("target", other, apply) || binding.GuardFrom("other", conn, apply) || binding.GuardFrom("target", nil, apply) || binding.GuardFrom("target", conn, nil) || called {
		t.Fatal("wrong source reached mutation")
	}
	if !binding.GuardFrom("target", conn, apply) || !called {
		t.Fatal("original current source rejected")
	}
	reg.Unregister(conn)
	called = false
	if binding.GuardFrom("target", conn, apply) || called {
		t.Fatal("unregistered source reached mutation")
	}
}

func TestStreamBindingOutboundRemainsPinnedAcrossReplacement(t *testing.T) {
	for _, binary := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "binary"}[binary], func(t *testing.T) {
			old, oldPeer := streamBindingPair(t, binary)
			next, nextPeer := streamBindingPair(t, binary)
			reg := NewConnRegistry(1)
			if !reg.Register("target", old) {
				t.Fatal("register")
			}
			binding, err := reg.BindStream("target")
			if err != nil {
				t.Fatal(err)
			}
			if err := binding.SendFrame(protocol.StreamFrame{StreamID: "old", Op: "open", Address: "example.test:80"}); err != nil {
				t.Fatal(err)
			}
			if got := streamBindingRead(t, oldPeer, binary); got.StreamID != "old" || got.Op != "open" {
				t.Fatalf("open=%+v", got)
			}
			if err := binding.SendData("old", []byte("owned")); err != nil {
				t.Fatal(err)
			}
			if got := streamBindingRead(t, oldPeer, binary); got.Op != "data" || got.DataB64 != base64.StdEncoding.EncodeToString([]byte("owned")) {
				t.Fatalf("data=%+v", got)
			}
			if !reg.Register("target", next) {
				t.Fatal("replacement")
			}
			if !errors.Is(binding.SendData("old", []byte("must-not-retarget")), ErrStreamBindingRetired) || !errors.Is(binding.SendFrame(protocol.StreamFrame{StreamID: "old", Op: "close"}), ErrStreamBindingRetired) {
				t.Fatal("retired send accepted")
			}
			if binding.GuardFrom("target", old, func() bool { t.Error("retired callback"); return true }) || binding.GuardFrom("target", next, func() bool { t.Error("replacement inherited stream"); return true }) {
				t.Fatal("retired binding authorized")
			}
			fresh, err := reg.BindStream("target")
			if err != nil {
				t.Fatal(err)
			}
			if err := fresh.SendFrame(protocol.StreamFrame{StreamID: "new-marker", Op: "open"}); err != nil {
				t.Fatal(err)
			}
			// The first frame on the replacement must be this explicit new open.
			if got := streamBindingRead(t, nextPeer, binary); got.StreamID != "new-marker" || got.Op != "open" {
				t.Fatalf("old stream reached replacement: %+v", got)
			}
		})
	}
}

func TestStreamBindingQueuedWriteRechecksRegistration(t *testing.T) {
	old, _ := streamBindingPair(t, false)
	next, nextPeer := streamBindingPair(t, false)
	reg := NewConnRegistry(1)
	reg.Register("target", old)
	binding, err := reg.BindStream("target")
	if err != nil {
		t.Fatal(err)
	}
	binding.entry.mu.Lock()
	locked := true
	defer func() {
		if locked {
			binding.entry.mu.Unlock()
		}
	}()
	result := make(chan error, 1)
	started := make(chan struct{})
	go func() { close(started); result <- binding.SendData("old", []byte("queued")) }()
	<-started
	if !reg.Register("target", next) {
		t.Fatal("replacement")
	}
	binding.entry.mu.Unlock()
	locked = false
	select {
	case err := <-result:
		if !errors.Is(err, ErrStreamBindingRetired) {
			t.Fatalf("queued send=%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued send stuck")
	}
	fresh, err := reg.BindStream("target")
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.SendFrame(protocol.StreamFrame{StreamID: "fresh", Op: "open"}); err != nil {
		t.Fatal(err)
	}
	if got := streamBindingRead(t, nextPeer, false); got.StreamID != "fresh" {
		t.Fatalf("queued old bytes retargeted: %+v", got)
	}
}

func TestStreamBindingOriginProperty(t *testing.T) {
	property := func(wrongNode, wrongSocket, retired, reusedSocket bool) bool {
		reg := NewConnRegistry(0)
		source, other := &websocket.Conn{}, &websocket.Conn{}
		entry := &ConnEntry{NodeID: "target", Conn: source}
		reg.byID["target"], reg.byConn[source] = entry, entry
		binding, err := reg.BindStream("target")
		if err != nil {
			return false
		}
		if retired {
			delete(reg.byConn, source)
			nextSocket := other
			if reusedSocket {
				nextSocket = source
			}
			next := &ConnEntry{NodeID: "target", Conn: nextSocket}
			reg.byID["target"], reg.byConn[nextSocket] = next, next
		}
		node, socket := "target", source
		if wrongNode {
			node = "other"
		}
		if wrongSocket {
			socket = other
		}
		effects := 0
		got := binding.GuardFrom(node, socket, func() bool { effects++; return true })
		want := !wrongNode && !wrongSocket && !retired
		return got == want && effects == map[bool]int{false: 0, true: 1}[want]
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

func TestStreamBindingGuardReplacementRace(t *testing.T) {
	reg := NewConnRegistry(0)
	source := &websocket.Conn{}
	entry := &ConnEntry{NodeID: "target", Conn: source}
	reg.byID["target"], reg.byConn[source] = entry, entry
	binding, err := reg.BindStream("target")
	if err != nil {
		t.Fatal(err)
	}
	var effects atomic.Int64
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			binding.GuardFrom("target", source, func() bool { effects.Add(1); return true })
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			reg.mu.Lock()
			next := &ConnEntry{NodeID: "target", Conn: source}
			reg.byID["target"], reg.byConn[source] = next, next
			reg.mu.Unlock()
		}
	}()
	wg.Wait()
	before := effects.Load()
	if binding.GuardFrom("target", source, func() bool { effects.Add(1); return true }) || effects.Load() != before {
		t.Fatal("retired generation authorized after replacement completed")
	}
}
