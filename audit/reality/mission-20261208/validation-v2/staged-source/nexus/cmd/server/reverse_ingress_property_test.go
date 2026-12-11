package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/audit"
	"github.com/omega-vps/nexus/internal/capability"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/lb"
	"github.com/omega-vps/nexus/internal/lifecycle"
	"github.com/omega-vps/nexus/internal/mount"
	"github.com/omega-vps/nexus/internal/reverse"
	"github.com/omega-vps/protocol"
)

const reverseIngressWait = 5 * time.Second

// Follow the real-socket fixture in security_repair_property_test.go. The existing
// wsAuthorization seam validates synthetic per-node credentials; serveWS itself
// performs authentication, heartbeat registration, decoding and source forwarding.
// This does not exercise credential-store enrollment or production TLS deployment.
type reverseIngressFixture struct {
	server   *httptest.Server
	registry *fleet.ConnRegistry
	hub      *reverse.Hub
	peers    []*reverseIngressPeer
}

type reverseIngressPeer struct {
	conn   *websocket.Conn
	binary bool
	frames chan protocol.Envelope
	pongs  chan string
	done   chan struct{}
	err    error // Written by the reader before done closes; read only after done.
	fences int
}

type reverseIngressRead struct {
	data []byte
	err  error
}

func newReverseIngressFixture(t *testing.T) *reverseIngressFixture {
	t.Helper()
	manager, err := fleet.NewManager(filepath.Join(t.TempDir(), "fleet.db"))
	if err != nil {
		t.Fatal(err)
	}
	logger, err := audit.NewLogger("")
	if err != nil {
		manager.Stop()
		t.Fatal(err)
	}
	registry := fleet.NewConnRegistry(8)
	hub := reverse.NewHub(registry)
	lifecycleManager := lifecycle.NewManager(manager, registry, nil)
	storage := mount.NewNodeStorageManager()
	graph := capability.NewGraph()
	balancer := lb.New()
	credentials := map[string]string{
		"fixture-owner": "reverse-ingress-test-owner",
		"fixture-other": "reverse-ingress-test-other",
	}
	authorization := wsAuthorization{
		Admin: func(string) bool { return false },
		DeviceToken: func(token string) bool {
			for _, credential := range credentials {
				if token == credential {
					return true
				}
			}
			return false
		},
		Device: func(token, nodeID, group string, bind bool) bool {
			credential, exists := credentials[nodeID]
			return exists && token == credential && (!bind || group == "fixture-group")
		},
	}
	fixture := &reverseIngressFixture{registry: registry, hub: hub}
	var handlers sync.WaitGroup
	fixture.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		serveWS(w, r, manager, registry, hub, "", balancer, nil,
			lifecycleManager, storage, logger, nil, graph, nil,
			newTerminalSessions(), newTerminalSessions(), authorization)
	}))
	t.Cleanup(func() {
		for _, peer := range fixture.peers {
			_ = peer.conn.Close()
		}
		fixture.server.Close()
		done := make(chan struct{})
		go func() { handlers.Wait(); close(done) }()
		select {
		case <-done:
			lifecycleManager.Stop()
			manager.Stop()
			_ = logger.Close()
		case <-time.After(reverseIngressWait):
			// Do not close dependencies still in use by a stuck handler.
			t.Error("serveWS fixture handlers did not stop")
		}
	})
	return fixture
}

func (f *reverseIngressFixture) device(t *testing.T, nodeID string, binary bool) *reverseIngressPeer {
	t.Helper()
	dialer := websocket.Dialer{HandshakeTimeout: reverseIngressWait}
	if binary {
		dialer.Subprotocols = []string{protocol.BinaryProtocolName}
	}
	credential := "reverse-ingress-test-owner"
	if nodeID == "fixture-other" {
		credential = "reverse-ingress-test-other"
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+credential)
	conn, response, err := dialer.Dial("ws"+strings.TrimPrefix(f.server.URL, "http"), header)
	if response != nil {
		_ = response.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	peer := &reverseIngressPeer{
		conn: conn, binary: binary, frames: make(chan protocol.Envelope, 32),
		pongs: make(chan string, 8), done: make(chan struct{}),
	}
	f.peers = append(f.peers, peer)
	if binary && conn.Subprotocol() != protocol.BinaryProtocolName {
		t.Fatal("binary WebSocket subprotocol was not negotiated")
	}
	conn.SetPongHandler(func(data string) error {
		if err := conn.SetReadDeadline(time.Now().Add(reverseIngressWait)); err != nil {
			return err
		}
		select {
		case peer.pongs <- data:
			return nil
		default:
			return errors.New("reverse ingress fixture pong queue full")
		}
	})
	go peer.readLoop()
	peer.envelope(t, protocol.MarshalHeartbeat(protocol.Heartbeat{
		NodeID: nodeID, NodeGroup: "fixture-group", Token: credential,
		Platform: "linux", Distro: "fixture", Arch: "amd64", RAMTotal: 1024,
	}))
	// The server handles heartbeat before the following ping. Its matching pong
	// establishes registration completion without polling registry state or sleeps.
	peer.fence(t)
	if _, err := f.registry.BindStream(nodeID); err != nil {
		t.Fatalf("authenticated heartbeat did not register %s: %v", nodeID, err)
	}
	return peer
}

func (p *reverseIngressPeer) readLoop() {
	defer close(p.done)
	for {
		if err := p.conn.SetReadDeadline(time.Now().Add(reverseIngressWait)); err != nil {
			p.err = err
			return
		}
		_, raw, err := p.conn.ReadMessage()
		if err != nil {
			p.err = err
			return
		}
		var envelope protocol.Envelope
		if protocol.IsBinaryFrame(raw) {
			envelope, err = protocol.UnmarshalEnvBinary(raw)
		} else {
			err = json.Unmarshal(raw, &envelope)
		}
		if err != nil {
			p.err = err
			return
		}
		select {
		case p.frames <- envelope:
		default:
			p.err = errors.New("reverse ingress fixture frame queue full")
			return
		}
	}
}

func (p *reverseIngressPeer) envelope(t *testing.T, envelope protocol.Envelope) {
	t.Helper()
	kind, payload := websocket.TextMessage, protocol.MarshalEnv(envelope)
	if p.binary {
		kind, payload = websocket.BinaryMessage, protocol.MarshalEnvBinary(envelope)
	}
	if err := p.conn.SetWriteDeadline(time.Now().Add(reverseIngressWait)); err != nil {
		t.Fatal(err)
	}
	if err := p.conn.WriteMessage(kind, payload); err != nil {
		t.Fatal(err)
	}
}

func (p *reverseIngressPeer) data(t *testing.T, streamID string, payload []byte, binaryData bool) {
	t.Helper()
	if !binaryData {
		p.envelope(t, protocol.NewEnvelope(protocol.TypeStreamFrame, protocol.StreamFrame{
			StreamID: streamID, Op: "data", DataB64: base64.StdEncoding.EncodeToString(payload),
		}))
		return
	}
	if err := p.conn.SetWriteDeadline(time.Now().Add(reverseIngressWait)); err != nil {
		t.Fatal(err)
	}
	if err := p.conn.WriteMessage(websocket.BinaryMessage, protocol.MarshalStreamDataBinary(streamID, payload)); err != nil {
		t.Fatal(err)
	}
}

func (p *reverseIngressPeer) frame(t *testing.T, streamID, op string) {
	t.Helper()
	p.envelope(t, protocol.NewEnvelope(protocol.TypeStreamFrame, protocol.StreamFrame{
		StreamID: streamID, Op: op, Error: "fixture peer error",
	}))
}

func (p *reverseIngressPeer) fence(t *testing.T) {
	t.Helper()
	p.fences++
	marker := fmt.Sprintf("reverse-ingress-%d", p.fences)
	if err := p.conn.WriteControl(websocket.PingMessage, []byte(marker), time.Now().Add(reverseIngressWait)); err != nil {
		t.Fatal(err)
	}
	timer := time.NewTimer(reverseIngressWait)
	defer timer.Stop()
	for {
		select {
		case pong := <-p.pongs:
			if pong == marker {
				return
			}
		case <-p.done:
			t.Fatalf("serveWS disconnected before ingress fence: %v", p.err)
		case <-timer.C:
			t.Fatal("serveWS did not process the ingress fence")
		}
	}
}

func (f *reverseIngressFixture) stream(t *testing.T, peer *reverseIngressPeer) (net.Conn, string) {
	t.Helper()
	conn, err := f.hub.Dial(context.Background(), "fixture-owner", "example.test:80")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	select {
	case envelope := <-peer.frames:
		var frame protocol.StreamFrame
		if envelope.Type != protocol.TypeStreamFrame || json.Unmarshal(envelope.Data, &frame) != nil || frame.Op != "open" || frame.StreamID == "" {
			t.Fatal("expected the new stream open as the first outbound frame")
		}
		return conn, frame.StreamID
	case <-peer.done:
		t.Fatalf("owner disconnected before stream open: %v", peer.err)
	case <-time.After(reverseIngressWait):
		t.Fatal("owner did not receive stream open")
	}
	return nil, ""
}

func startReverseIngressRead(conn net.Conn, size int) <-chan reverseIngressRead {
	result := make(chan reverseIngressRead, 1)
	go func() {
		payload := make([]byte, size)
		n, err := io.ReadFull(conn, payload)
		result <- reverseIngressRead{data: payload[:n], err: err}
	}()
	return result
}

func expectReverseIngressData(t *testing.T, conn net.Conn, expected string) {
	t.Helper()
	select {
	case result := <-startReverseIngressRead(conn, len(expected)):
		if result.err != nil || string(result.data) != expected {
			t.Fatalf("stream ownership changed: got %q err=%v, want %q", result.data, result.err, expected)
		}
	case <-time.After(reverseIngressWait):
		_ = conn.Close()
		t.Fatal("matching authenticated stream data did not arrive")
	}
}

func expectReverseIngressClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	select {
	case result := <-startReverseIngressRead(conn, 1):
		if len(result.data) != 0 || result.err == nil {
			t.Fatalf("expected stream completion, got %q err=%v", result.data, result.err)
		}
	case <-time.After(reverseIngressWait):
		_ = conn.Close()
		t.Fatal("matching authenticated stream completion did not arrive")
	}
}

func TestServeWSReverseIngressSourceOwnershipProperty(t *testing.T) {
	for _, binary := range []bool{false, true} {
		t.Run(map[bool]string{false: "json-envelope", true: "binary-envelope"}[binary], func(t *testing.T) {
			fixture := newReverseIngressFixture(t)
			owner := fixture.device(t, "fixture-owner", binary)
			other := fixture.device(t, "fixture-other", binary)
			conn, streamID := fixture.stream(t, owner)
			if fixture.registry.Count() != 2 {
				t.Fatal("both authenticated devices must remain registered")
			}
			// A reproducible sequence exercises both data codecs and both terminal
			// control operations. A legitimate marker after each fenced forgery
			// proves byte integrity and continued stream liveness, without sleeps.
			for step := 0; step < 16; step++ {
				switch step % 4 {
				case 0:
					other.data(t, streamID, []byte("forged-data"), false)
				case 1:
					other.data(t, streamID, []byte("forged-data"), true)
				case 2:
					other.frame(t, streamID, "close")
				case 3:
					other.frame(t, streamID, "error")
				}
				other.fence(t)
				marker := fmt.Sprintf("owned-%02d", step)
				owner.data(t, streamID, []byte(marker), step%2 == 0)
				owner.fence(t)
				expectReverseIngressData(t, conn, marker)
			}
			owner.frame(t, streamID, "close")
			owner.fence(t)
			expectReverseIngressClosed(t, conn)
			failed, failedID := fixture.stream(t, owner)
			owner.frame(t, failedID, "error")
			owner.fence(t)
			expectReverseIngressClosed(t, failed)
		})
	}
}

func TestServeWSReverseIngressReplacementGenerationProperty(t *testing.T) {
	for _, binary := range []bool{false, true} {
		t.Run(map[bool]string{false: "json-envelope", true: "binary-envelope"}[binary], func(t *testing.T) {
			fixture := newReverseIngressFixture(t)
			original := fixture.device(t, "fixture-owner", binary)
			oldConn, oldID := fixture.stream(t, original)
			original.data(t, oldID, []byte("before-replacement"), false)
			original.fence(t)
			expectReverseIngressData(t, oldConn, "before-replacement")
			replacement := fixture.device(t, "fixture-owner", binary)
			select {
			case <-original.done:
			case <-time.After(reverseIngressWait):
				t.Fatal("registry replacement did not close the retired socket")
			}
			if fixture.registry.Count() != 1 {
				t.Fatal("replacement changed logical device count")
			}
			// A real replaced socket is closed by Register, so it cannot inject a
			// post-replacement frame through serveWS. Exercise the current same-node
			// replacement against the old stream instead; it must not inherit it.
			pending := startReverseIngressRead(oldConn, 1)
			replacement.data(t, oldID, []byte("forged-json"), false)
			replacement.data(t, oldID, []byte("forged-binary"), true)
			replacement.frame(t, oldID, "close")
			replacement.frame(t, oldID, "error")
			replacement.fence(t)
			// The fence proves processing, not a stream read deadline (those are
			// explicitly not implemented). Observe a bounded quiet window, then
			// close locally to release the reader. Direct hub/binding tests cover
			// deterministic retired-source rejection without this timing boundary.
			select {
			case result := <-pending:
				t.Fatalf("replacement affected old stream: %q err=%v", result.data, result.err)
			case <-time.After(200 * time.Millisecond):
			}
			if n, err := oldConn.Write([]byte("must-not-retarget")); n != 0 || !errors.Is(err, fleet.ErrStreamBindingRetired) {
				t.Fatalf("old stream write n=%d err=%v", n, err)
			}
			_ = oldConn.Close()
			select {
			case result := <-pending:
				if len(result.data) != 0 || result.err == nil {
					t.Fatalf("old stream received replacement bytes: %q err=%v", result.data, result.err)
				}
			case <-time.After(reverseIngressWait):
				t.Fatal("local close did not release the old stream reader")
			}
			// A first-frame open also catches an old data/close being retargeted.
			fresh, freshID := fixture.stream(t, replacement)
			for index, binaryData := range []bool{false, true} {
				marker := fmt.Sprintf("fresh-generation-%d", index)
				replacement.data(t, freshID, []byte(marker), binaryData)
				replacement.fence(t)
				expectReverseIngressData(t, fresh, marker)
			}
			replacement.frame(t, freshID, "close")
			replacement.fence(t)
			expectReverseIngressClosed(t, fresh)
		})
	}
}
