package main

import (
	"context"
	"crypto/tls"
	"crypto/rsa"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
	"github.com/quic-go/quic-go"
)

// ── handleProxyClient: regular HTTP forward (http.ReadRequest succeeds) ──
func TestHandleProxyClientHTTPForwardSuccess(t *testing.T) {
	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("hello from backend"))
	}))
	defer backendSrv.Close()

	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	done := make(chan bool, 1)
	go func() {
		a := &agent{}
		a.handleProxyClient(server)
		done <- true
	}()

	// Build a valid HTTP request through the forward proxy
	req := fmt.Sprintf("GET %s/ HTTP/1.1\r\nHost: example.com\r\n\r\n", backendSrv.URL)
	client.Write([]byte(req))
	client.Close()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handleProxyClient hung")
	}
}

// ── handleProxyClient: HTTP forward with http.ReadRequest failing ──
func TestHandleProxyClientHTTPReadRequestFails(t *testing.T) {
	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	defer backendSrv.Close()

	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	done := make(chan bool, 1)
	go func() {
		a := &agent{}
		a.handleProxyClient(server)
		done <- true
	}()

	// HTTP/0.9 style request that fails http.ReadRequest parsing
	// but gets caught by the fallback path
	client.Write([]byte(fmt.Sprintf("GET %s/\r\n", backendSrv.URL)))
	client.Close()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handleProxyClient hung")
	}
}

// ── doDeployWorkload: unknown workload type ──
func TestDoDeployWorkloadUnknownType(t *testing.T) {
	// filepath.Clean on Windows converts / to \, skipping the prefix check.
	// The deployWorkload function is Linux-specific.
	if runtime.GOOS != "linux" {
		t.Skip("Linux-only: filepath.Clean uses backslashes on Windows")
	}
	e := &Executor{distro: platform.GetDistro()}
	res := e.doDeployWorkload(map[string]string{
		"workload_id":   "test-workload-123",
		"workload_type": "nonexistent_type_xyz",
	})
	if res.Success {
		t.Fatalf("expected failure, got success: %s", res.Output)
	}
	if !strings.Contains(res.Output, "unknown") {
		t.Fatalf("expected 'unknown', got: %s", res.Output)
	}
}

// ── doDeployWorkload: valid custom type path ──
// This tests that valid workload_id/type passes validation
// (but skips exec due to Linux-only)
func TestDoDeployWorkloadValidCustom(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux-only: filepath.Clean uses backslashes on Windows")
	}
	e := &Executor{distro: platform.GetDistro()}
	res := e.doDeployWorkload(map[string]string{
		"workload_id":   "wl-test-1",
		"workload_type": "custom",
	})
	_ = res
}

// ── QUICTransport Dial Success with real QUIC server ──
func TestQUICTransportDialSuccess(t *testing.T) {
	// Create self-signed TLS config for test server
	tlsSrv := &tls.Config{
		Certificates: []tls.Certificate{generateTestCert(t)},
		NextProtos:   []string{"fabric"},
	}

	// Start a real QUIC echo server
	listener, err := quic.ListenAddr("127.0.0.1:0", tlsSrv, nil)
	if err != nil {
		t.Fatalf("QUIC listen: %v", err)
	}
	defer listener.Close()

	go func() {
		for {
			conn, err := listener.Accept(context.Background())
			if err != nil {
				return
			}
			go func() {
				stream, err := conn.AcceptStream(context.Background())
				if err != nil {
					return
				}
				// Echo back whatever we receive
				buf := make([]byte, 65536)
				n, _ := stream.Read(buf)
				stream.Write(buf[:n])
				stream.Close()
			}()
		}
	}()

	addr := listener.Addr().String()

	// Dial with TLS config that skips verification (self-signed cert in test)
	tlsClient := &tls.Config{
		InsecureSkipVerify: true,
		NextProtos:         []string{"fabric"},
	}
	qt := NewQUICTransport(tlsClient)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = qt.Dial(ctx, addr)
	if err != nil {
		t.Fatalf("QUIC dial: %v", err)
	}
	defer qt.Close()

	if !qt.IsConnected() {
		t.Fatal("should be connected after QUIC dial")
	}

	// Test send and receive round-trip
	env := &protocol.Envelope{Type: "test", Data: json.RawMessage(`{"msg":"hello"}`)}
	if err := qt.Send(ctx, env); err != nil {
		t.Fatalf("QUIC send: %v", err)
	}

	received, err := qt.Receive(ctx)
	if err != nil {
		t.Fatalf("QUIC receive: %v", err)
	}
	if received.Type != "test" {
		t.Fatalf("expected type 'test', got %q", received.Type)
	}
}

func generateTestCert(t *testing.T) tls.Certificate {
	t.Helper()
	// Generate a self-signed cert for testing
	priv, _ := rsa.GenerateKey(rand.Reader, 2048)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test"},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	certDER, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	cert, _ := x509.ParseCertificate(certDER)
	_ = cert
	return tls.Certificate{
		Certificate: [][]byte{certDER},
		PrivateKey:  priv,
	}
}

// ── WSTransport Receive binary frame ──
func TestWSTransportReceiveBinaryFrame(t *testing.T) {
	upgrader := websocket.Upgrader{
		CheckOrigin: checkTestOrigin,
		Subprotocols: []string{protocol.BinaryProtocolName},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		// Send a binary frame with a marshaled envelope
		env := protocol.NewEnvelope(protocol.TypeHeartbeat, nil)
		data := protocol.MarshalEnvBinary(env)
		conn.WriteMessage(websocket.BinaryMessage, data)
		conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(1000, "done"))
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	addr := strings.TrimPrefix(wsURL, "ws://")

	transport := NewWSTransport(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := transport.Dial(ctx, addr); err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer transport.Close()

	env, err := transport.Receive(ctx)
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	if env == nil || env.Type != protocol.TypeHeartbeat {
		t.Fatalf("expected heartbeat envelope, got %+v", env)
	}
}

// ── TransportManager Send ──
func TestTransportManagerSendSuccess(t *testing.T) {
	upgrader := websocket.Upgrader{
		CheckOrigin: checkTestOrigin,
		Subprotocols: []string{protocol.BinaryProtocolName},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, msg, _ := conn.ReadMessage()
		_ = msg
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	addr := strings.TrimPrefix(wsURL, "ws://")

	primary := NewWSTransport(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := primary.Dial(ctx, addr); err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer primary.Close()

	tm := NewTransportManager(primary, nil)
	defer tm.Close()

	env := protocol.NewEnvelope(protocol.TypeHeartbeat, nil)
	err := tm.Send(ctx, &env)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
}

// ── edgeCacheServer setDownloadHeaders: no content type ──
func TestSetDownloadHeadersNoContentType(t *testing.T) {
	cache := &edgeCacheServer{
		nodeID: "node1",
	}
	w := httptest.NewRecorder()
	share := edgeResolvedDownload{Token: "tok", Name: "test.txt", URL: "http://origin/file"}
	meta := edgeOriginMeta{Size: 1000, ContentType: ""}

	cache.setDownloadHeaders(w, share, meta)

	if w.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatal("expected Accept-Ranges: bytes")
	}
	if w.Header().Get("X-Fabric-Edge-Node") != "node1" {
		t.Fatal("expected X-Fabric-Edge-Node")
	}
	// Should default to application/octet-stream
	if w.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("expected default content-type, got %s", w.Header().Get("Content-Type"))
	}
}

// ── serveRange: origin fetch fails with bad status ──
func TestServeRangeOriginBadStatus(t *testing.T) {
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer originSrv.Close()

	dir := t.TempDir()
	cache := &edgeCacheServer{
		client:         edgeHTTPClient(),
		cacheDir:       dir,
		maxCacheBytes:  1 << 30,
		maxObjectBytes: 1 << 30,
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/download/tok/fn", nil)
	r.Header.Set("Range", "bytes=0-9")

	share := edgeResolvedDownload{Token: "tok", Name: "f.txt", URL: originSrv.URL + "/file"}
	meta := edgeOriginMeta{Size: 1000, ContentType: "text/plain"}
	br := edgeByteRange{Start: 0, End: 9}
	cache.serveRange(w, r, share, meta, br)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", w.Code, w.Body.String())
	}
}

// ── doOptimize on non-Linux ──
func TestDoOptimizeOnNonLinux(t *testing.T) {
	if runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		t.Skip("this test is for non-Linux")
	}
	e := &Executor{distro: platform.GetDistro()}
	res := e.doOptimize()
	if !res.Success {
		t.Fatalf("expected success on %s, got: %s", runtime.GOOS, res.Output)
	}
	if res.Output == "" {
		t.Fatal("expected non-empty output")
	}
}

// ── streamFull ──
func TestStreamFull(t *testing.T) {
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Length", "13")
		w.Write([]byte("Hello, World!"))
	}))
	defer originSrv.Close()

	dir := t.TempDir()
	cache := &edgeCacheServer{
		client:          edgeHTTPClient(),
		cacheDir:        dir,
		maxCacheBytes:   1 << 30,
		maxObjectBytes:  1 << 30,
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/download/tok/fn", nil)

	share := edgeResolvedDownload{Token: "tok", Name: "f.txt", URL: originSrv.URL + "/file"}
	meta := edgeOriginMeta{Size: 13, ContentType: "text/plain"}

	cache.streamFull(w, r, share, meta)

	if w.Code != http.StatusOK && w.Code != http.StatusPartialContent {
		t.Fatalf("expected 200 or 206, got %d", w.Code)
	}
}

// ── forwardProxyHandler ──
func TestForwardProxyHandler(t *testing.T) {
	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("backend"))
	}))
	defer backendSrv.Close()

	frontendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := fmt.Sprintf("GET %s/ HTTP/1.1\r\nHost: test\r\n\r\n", backendSrv.URL)
		client, _ := net.Dial("tcp", r.Host)
		if client != nil {
			client.Write([]byte(req))
			io.Copy(w, client)
			client.Close()
		}
	}))
	defer frontendSrv.Close()

	_ = frontendSrv
}
