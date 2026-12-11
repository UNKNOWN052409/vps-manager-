package reverse

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

func reverseOriginPair(t *testing.T, binary bool) (*websocket.Conn, *websocket.Conn) {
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
	source, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case peer := <-peers:
		t.Cleanup(func() { _ = source.Close(); _ = peer.Close() })
		return source, peer
	case <-time.After(3 * time.Second):
		_ = source.Close()
		t.Fatal("missing reverse source peer")
		return nil, nil
	}
}

func reverseOriginWire(t *testing.T, peer *websocket.Conn) protocol.StreamFrame {
	t.Helper()
	_ = peer.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, raw, err := peer.ReadMessage()
	if err != nil {
		t.Fatal(err)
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

func reverseOriginOpen(t *testing.T, hub *Hub, peer *websocket.Conn) *Conn {
	t.Helper()
	conn, err := hub.Dial(context.Background(), "target", "example.test:80")
	if err != nil {
		t.Fatal(err)
	}
	stream, ok := conn.(*Conn)
	if !ok {
		t.Fatal("unexpected connection type")
	}
	if frame := reverseOriginWire(t, peer); frame.Op != "open" || frame.StreamID != stream.streamID {
		t.Fatalf("open=%+v", frame)
	}
	return stream
}

func reverseOriginUnchanged(t *testing.T, hub *Hub, stream *Conn) {
	t.Helper()
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.byID[stream.streamID] != stream || len(stream.readCh) != 0 || len(stream.errCh) != 0 {
		t.Fatal("rejected origin changed stream mapping or channels")
	}
	select {
	case <-stream.closed:
		t.Fatal("rejected origin closed stream")
	default:
	}
}

func TestReverseOriginRejectsCrossNodeAndAnonymousWithoutEffects(t *testing.T) {
	source, peer := reverseOriginPair(t, false)
	other, _ := reverseOriginPair(t, false)
	reg := fleet.NewConnRegistry(2)
	if !reg.Register("target", source) || !reg.Register("other", other) {
		t.Fatal("register")
	}
	hub := NewHub(reg)
	stream := reverseOriginOpen(t, hub, peer)
	for _, op := range []string{"data", "close", "error"} {
		frame := protocol.StreamFrame{StreamID: stream.streamID, Op: op, DataB64: "c3Bvb2Y=", Error: "spoof"}
		if hub.Deliver(frame) || hub.DeliverFrom("other", other, frame) || hub.DeliverFrom("target", other, frame) || hub.DeliverFrom("other", source, frame) || hub.DeliverFrom("target", nil, frame) {
			t.Fatalf("spoof accepted for %s", op)
		}
		reverseOriginUnchanged(t, hub, stream)
	}
	if hub.DeliverData(stream.streamID, []byte("spoof")) || hub.DeliverDataFrom("other", other, stream.streamID, []byte("spoof")) || hub.DeliverDataFrom("target", other, stream.streamID, []byte("spoof")) {
		t.Fatal("binary spoof accepted")
	}
	reverseOriginUnchanged(t, hub, stream)
	payload := []byte("owned")
	if !hub.DeliverDataFrom("target", source, stream.streamID, payload) {
		t.Fatal("owner data rejected")
	}
	payload[0] = 'X'
	buf := make([]byte, 5)
	if n, err := stream.Read(buf); err != nil || n != 5 || string(buf) != "owned" {
		t.Fatalf("queued payload ownership n=%d err=%v data=%q", n, err, buf)
	}
	if !hub.DeliverFrom("target", source, protocol.StreamFrame{StreamID: stream.streamID, Op: "data", DataB64: "anNvbg=="}) {
		t.Fatal("owner JSON rejected")
	}
	if n, err := stream.Read(buf[:4]); err != nil || n != 4 || string(buf[:4]) != "json" {
		t.Fatal("JSON data changed")
	}
	if !hub.DeliverFrom("target", source, protocol.StreamFrame{StreamID: stream.streamID, Op: "close"}) {
		t.Fatal("owner close rejected")
	}
	if hub.DeliverFrom("target", source, protocol.StreamFrame{StreamID: stream.streamID, Op: "close"}) {
		t.Fatal("duplicate close accepted")
	}
}

func TestReverseOriginRetiredAndReplacementSocketCannotInheritStream(t *testing.T) {
	old, oldPeer := reverseOriginPair(t, false)
	next, nextPeer := reverseOriginPair(t, false)
	reg := fleet.NewConnRegistry(1)
	reg.Register("target", old)
	hub := NewHub(reg)
	stream := reverseOriginOpen(t, hub, oldPeer)
	if !reg.Register("target", next) {
		t.Fatal("replacement")
	}
	for _, socket := range []*websocket.Conn{old, next} {
		for _, op := range []string{"data", "close", "error"} {
			if hub.DeliverFrom("target", socket, protocol.StreamFrame{StreamID: stream.streamID, Op: op, DataB64: "c3Bvb2Y="}) {
				t.Fatal("retired stream accepted frame")
			}
		}
		if hub.DeliverDataFrom("target", socket, stream.streamID, []byte("spoof")) {
			t.Fatal("retired stream accepted binary data")
		}
	}
	reverseOriginUnchanged(t, hub, stream)
	if n, err := stream.Write([]byte("must-not-retarget")); n != 0 || !errors.Is(err, fleet.ErrStreamBindingRetired) {
		t.Fatalf("retired write n=%d err=%v", n, err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	fresh := reverseOriginOpen(t, hub, nextPeer)
	// The open above must be the replacement's first frame: no old data/close.
	if !hub.DeliverDataFrom("target", next, fresh.streamID, []byte("fresh")) {
		t.Fatal("fresh generation rejected")
	}
	if !hub.DeliverFrom("target", next, protocol.StreamFrame{StreamID: fresh.streamID, Op: "close"}) {
		t.Fatal("fresh close rejected")
	}
}

func TestReverseOriginPeerCloseAndOverflowNeverEchoOrBlock(t *testing.T) {
	for _, op := range []string{"close", "error", "overflow"} {
		t.Run(op, func(t *testing.T) {
			source, peer := reverseOriginPair(t, false)
			reg := fleet.NewConnRegistry(1)
			reg.Register("target", source)
			hub := NewHub(reg)
			stream := reverseOriginOpen(t, hub, peer)
			if op == "overflow" {
				for i := 0; i < cap(stream.readCh); i++ {
					if !hub.DeliverDataFrom("target", source, stream.streamID, []byte("queued")) {
						t.Fatal("premature overflow")
					}
				}
			}
			done := make(chan bool, 1)
			go func() {
				if op == "overflow" {
					done <- hub.DeliverDataFrom("target", source, stream.streamID, []byte("overflow"))
					return
				}
				done <- hub.DeliverFrom("target", source, protocol.StreamFrame{StreamID: stream.streamID, Op: op, Error: "peer failure"})
			}()
			select {
			case accepted := <-done:
				if accepted != (op != "overflow") {
					t.Fatalf("accepted=%v", accepted)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("peer completion blocked inside registry guard")
			}
			hub.mu.Lock()
			_, mapped := hub.byID[stream.streamID]
			hub.mu.Unlock()
			if mapped {
				t.Fatal("closed stream retained mapping")
			}
			select {
			case <-stream.closed:
			default:
				t.Fatal("stream not closed")
			}
			_ = stream.Close()
			// A fresh open is a positive fence: the preceding peer close/error,
			// overflow and idempotent Close must not have echoed any frame.
			fresh := reverseOriginOpen(t, hub, peer)
			if !hub.DeliverFrom("target", source, protocol.StreamFrame{StreamID: fresh.streamID, Op: "close"}) {
				t.Fatal("cleanup close")
			}
		})
	}
}

func TestReverseOriginOutboundDataAndLocalCloseStayPinned(t *testing.T) {
	for _, binary := range []bool{false, true} {
		t.Run(fmt.Sprint(binary), func(t *testing.T) {
			source, peer := reverseOriginPair(t, binary)
			reg := fleet.NewConnRegistry(1)
			reg.Register("target", source)
			hub := NewHub(reg)
			stream := reverseOriginOpen(t, hub, peer)
			payload := []byte("outbound")
			if n, err := stream.Write(payload); n != len(payload) || err != nil {
				t.Fatalf("write n=%d err=%v", n, err)
			}
			if got := reverseOriginWire(t, peer); got.StreamID != stream.streamID || got.Op != "data" || got.DataB64 != base64.StdEncoding.EncodeToString(payload) {
				t.Fatalf("outbound=%+v", got)
			}
			if err := stream.Close(); err != nil {
				t.Fatal(err)
			}
			if got := reverseOriginWire(t, peer); got.StreamID != stream.streamID || got.Op != "close" {
				t.Fatalf("close=%+v", got)
			}
			_ = stream.Close()
			fresh := reverseOriginOpen(t, hub, peer)
			if !hub.DeliverFrom("target", source, protocol.StreamFrame{StreamID: fresh.streamID, Op: "close"}) {
				t.Fatal("cleanup")
			}
		})
	}
}

func TestReverseOriginGeneratedOperationSequences(t *testing.T) {
	source, peer := reverseOriginPair(t, false)
	other, _ := reverseOriginPair(t, false)
	reg := fleet.NewConnRegistry(2)
	reg.Register("target", source)
	reg.Register("other", other)
	hub := NewHub(reg)
	for seed := int64(0); seed < 64; seed++ {
		rng := rand.New(rand.NewSource(seed))
		stream := reverseOriginOpen(t, hub, peer)
		live := true
		for step := 0; step < 40; step++ {
			node, socket := "target", source
			wrong := rng.Intn(4)
			if wrong == 1 || wrong == 3 {
				node = "other"
			}
			if wrong == 2 || wrong == 3 {
				socket = other
			}
			op := rng.Intn(5)
			want := live && wrong == 0 && op != 4
			var got bool
			switch op {
			case 0:
				got = hub.DeliverDataFrom(node, socket, stream.streamID, []byte("bytes"))
			case 1:
				got = hub.DeliverFrom(node, socket, protocol.StreamFrame{StreamID: stream.streamID, Op: "data", DataB64: "Ynl0ZXM="})
			case 2:
				got = hub.DeliverFrom(node, socket, protocol.StreamFrame{StreamID: stream.streamID, Op: "close"})
			case 3:
				got = hub.DeliverFrom(node, socket, protocol.StreamFrame{StreamID: stream.streamID, Op: "error", Error: "generated"})
			case 4:
				got = hub.Deliver(protocol.StreamFrame{StreamID: stream.streamID, Op: "close"})
			}
			if got != want {
				t.Fatalf("seed=%d step=%d op=%d got=%v want=%v", seed, step, op, got, want)
			}
			if got && op < 2 {
				select {
				case payload := <-stream.readCh:
					if string(payload) != "bytes" {
						t.Fatal("payload")
					}
				default:
					t.Fatal("accepted data missing")
				}
			}
			if got && op >= 2 {
				live = false
			}
			hub.mu.Lock()
			mapped := hub.byID[stream.streamID] == stream
			queued := len(stream.readCh)
			hub.mu.Unlock()
			if mapped != live || queued != 0 {
				t.Fatalf("seed=%d step=%d unexpected effects", seed, step)
			}
		}
		if live && !hub.DeliverFrom("target", source, protocol.StreamFrame{StreamID: stream.streamID, Op: "close"}) {
			t.Fatal("cleanup")
		}
	}
}

func TestReverseOriginConcurrentDeliveryCloseAndReplacement(t *testing.T) {
	source, peer := reverseOriginPair(t, false)
	next, _ := reverseOriginPair(t, false)
	reg := fleet.NewConnRegistry(1)
	reg.Register("target", source)
	hub := NewHub(reg)
	stream := reverseOriginOpen(t, hub, peer)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 128; i++ {
			hub.DeliverDataFrom("target", source, stream.streamID, []byte("race"))
		}
	}()
	go func() { defer wg.Done(); reg.Register("target", next) }()
	go func() {
		defer wg.Done()
		hub.DeliverFrom("target", source, protocol.StreamFrame{StreamID: stream.streamID, Op: "close"})
	}()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("origin/replacement deadlock")
	}
	if hub.DeliverDataFrom("target", source, stream.streamID, []byte("late")) || hub.DeliverDataFrom("target", next, stream.streamID, []byte("inherited")) {
		t.Fatal("old stream authorized after replacement")
	}
	_ = stream.Close()
}
