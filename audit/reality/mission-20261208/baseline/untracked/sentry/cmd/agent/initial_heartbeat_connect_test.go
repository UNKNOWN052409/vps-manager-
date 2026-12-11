package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
	"github.com/omega-vps/sentry/internal/resource"
)

type initialHeartbeatInventory struct{}

func (initialHeartbeatInventory) Discover(context.Context) (*resource.Inventory, error) {
	bound := func(value int64) resource.CapacitySample {
		return resource.CapacitySample{State: resource.CapacityMeasured, Value: &value, Sources: []string{"fixture/observed"}}
	}
	return &resource.Inventory{
		AtUnixMS: 1700000000123, CPUCount: 4, MemTotalBytes: 8 << 30,
		Effective: resource.EffectiveResources{
			CPUMillicores: bound(4000), MemoryTotalBytes: bound(8 << 30), MemoryAvailableBytes: bound(3 << 30),
		},
	}, nil
}

type initialHeartbeatObservation struct {
	generation int
	frames     []protocol.Envelope
	err        error
}

// This fixture calls the production connectLoop, without a periodic heartbeat
// ticker. Registration must be a connection invariant rather than win a race
// against the immediate storage, startup and lifespan producers.
func startInitialHeartbeatConnectFixture(t *testing.T, storage, binary bool, observations chan<- initialHeartbeatObservation) *agent {
	t.Helper()
	t.Setenv("SENTRY_DISABLE_STORAGE", strconv.FormatBool(!storage))
	ctx, cancel := context.WithCancel(context.Background())
	var generation atomic.Int32
	var peersMu sync.Mutex
	var peers []*websocket.Conn
	upgrader := websocket.Upgrader{}
	if binary {
		upgrader.Subprotocols = []string{protocol.BinaryProtocolName}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			select {
			case observations <- initialHeartbeatObservation{err: err}:
			case <-ctx.Done():
			}
			return
		}
		defer conn.Close()
		peersMu.Lock()
		peers = append(peers, conn)
		peersMu.Unlock()
		got := initialHeartbeatObservation{generation: int(generation.Add(1))}
		want := []string{protocol.TypeHeartbeat}
		if storage {
			want = append(want, protocol.TypeStorageMount)
		}
		want = append(want, protocol.TypeStateEvent, protocol.TypeLifespan)
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		for i, kind := range want {
			messageType, data, readErr := conn.ReadMessage()
			if readErr != nil {
				got.err = readErr
				break
			}
			var env protocol.Envelope
			if messageType != websocket.TextMessage {
				got.err = fmt.Errorf("frame %d used message type %d", i, messageType)
				break
			}
			if err := json.Unmarshal(data, &env); err != nil {
				got.err = errors.New("invalid initial envelope JSON")
				break
			}
			got.frames = append(got.frames, env)
			if env.Type != kind {
				got.err = fmt.Errorf("frame %d: got %q, want %q", i, env.Type, kind)
				break
			}
		}
		select {
		case observations <- got:
		case <-ctx.Done():
			return
		}
		// A closed first connection drives a real reconnect, including the
		// production backoff. Keep the second alive until fixture cleanup.
		if got.generation >= 2 && got.err == nil {
			<-ctx.Done()
		}
	}))
	endpoint, err := url.Parse("ws" + strings.TrimPrefix(server.URL, "http") + "/ws")
	if err != nil {
		cancel()
		server.Close()
		t.Fatal(err)
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil {
		cancel()
		server.Close()
		t.Fatal(err)
	}
	a := &agent{
		id: "initial-heartbeat-node", token: "isolated-fixture-credential", group: "initial-heartbeat-group",
		baseHost: endpoint.Hostname(), basePort: port, nexusURL: *endpoint,
		statsCol: platform.NewCollector(), capacityInventory: initialHeartbeatInventory{},
		services:    []protocol.ServiceAdvert{{Name: "fixture-service", Port: 4321}},
		storagePort: 8081, storageDir: "/isolated-fixture-storage", tlsConf: &tls.Config{MinVersion: tls.VersionTLS12},
		ctx: ctx, cancel: cancel,
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		a.connMu.RLock()
		conn := a.conn
		a.connMu.RUnlock()
		if conn != nil {
			_ = conn.Close()
		}
		peersMu.Lock()
		for _, peer := range peers {
			_ = peer.Close()
		}
		peersMu.Unlock()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("actual connect loop did not stop during cleanup")
		}
		server.Close()
	})
	go func() {
		defer close(done)
		a.connectLoop(make(chan protocol.CommandResult))
	}()
	return a
}

func awaitInitialHeartbeatObservation(t *testing.T, observations <-chan initialHeartbeatObservation) initialHeartbeatObservation {
	t.Helper()
	select {
	case got := <-observations:
		return got
	case <-time.After(15 * time.Second):
		t.Fatal("actual connect/reconnect did not produce initial frames")
		return initialHeartbeatObservation{}
	}
}

func checkInitialHeartbeatFrames(t *testing.T, a *agent, got initialHeartbeatObservation, storage bool) {
	t.Helper()
	if got.err != nil {
		t.Fatalf("connection %d initial frame ordering failed: %v", got.generation, got.err)
	}
	wantCount := 3
	if storage {
		wantCount++
	}
	if len(got.frames) != wantCount {
		t.Fatalf("connection %d delivered %d initial frames, want %d", got.generation, len(got.frames), wantCount)
	}
	var heartbeat protocol.Heartbeat
	if err := json.Unmarshal(got.frames[0].Data, &heartbeat); err != nil {
		t.Fatal("invalid initial heartbeat JSON")
	}
	if heartbeat.NodeID != a.id || heartbeat.Token != a.token || heartbeat.NodeGroup != a.group {
		t.Fatal("initial heartbeat lost its node identity, authentication or group")
	}
	if heartbeat.Platform == "" || heartbeat.Arch == "" || heartbeat.Distro != platform.GetDistro().DistroSummary() {
		t.Fatal("initial heartbeat omitted platform telemetry")
	}
	if len(heartbeat.Services) != 1 || heartbeat.Services[0] != a.services[0] {
		t.Fatal("initial heartbeat omitted service advertisement")
	}
	if heartbeat.Sample == nil || heartbeat.Sample.Source != protocol.HeartbeatSourceHostOS || heartbeat.Sample.AtUnixMS <= 0 || len(heartbeat.Sample.Valid) != 6 {
		t.Fatal("initial heartbeat omitted full typed measurement metadata")
	}
	for _, key := range []string{"cpu", "ram", "disk", "network", "load", "uptime"} {
		valid, known := heartbeat.Sample.Valid[key]
		if !known || (valid && heartbeat.Sample.Errors[key] != "") {
			t.Fatalf("initial heartbeat lost conservative %s validity", key)
		}
	}
	if heartbeat.Sample.Valid["network"] && heartbeat.Sample.NetworkWindowMS <= 0 {
		t.Fatal("initial heartbeat network measurement lacks a sampling window")
	}
	if !heartbeat.Sample.Valid["network"] && (heartbeat.NetSent != 0 || heartbeat.NetRecv != 0) {
		t.Fatal("initial heartbeat emitted invalid network counters")
	}
	if heartbeat.Offering == nil || heartbeat.Offering.Capacity == nil || heartbeat.Offering.CPUCores != 4 || heartbeat.Offering.RAMGB != 8 {
		t.Fatal("initial heartbeat omitted measured resource offering")
	}
	capacity := heartbeat.Offering.Capacity
	if capacity.AtUnixMS != 1700000000123 || capacity.CPUMillicores.UpperBound == nil || *capacity.CPUMillicores.UpperBound != 4000 || capacity.MemoryTotalBytes.UpperBound == nil || *capacity.MemoryTotalBytes.UpperBound != 8<<30 {
		t.Fatal("initial heartbeat changed typed capacity bounds or observation time")
	}
	i := 1
	if storage {
		var mount protocol.StorageMount
		if err := json.Unmarshal(got.frames[i].Data, &mount); err != nil || mount.ID != "node-"+a.id || mount.Driver != protocol.StorageWebDAV || mount.MountPoint != "/mesh" || mount.Options["port"] != "8081" || mount.Options["dir"] != a.storageDir || mount.Options["tls"] != "true" {
			t.Fatal("post-registration storage advertisement changed")
		}
		i++
	}
	var startup protocol.StateEvent
	if err := json.Unmarshal(got.frames[i].Data, &startup); err != nil || startup.Type != protocol.StateNodeStartup || startup.NodeID != a.id || startup.Message != "agent connected" {
		t.Fatal("post-registration startup event changed")
	}
	var lifespan protocol.VPSLifespan
	if err := json.Unmarshal(got.frames[i+1].Data, &lifespan); err != nil || lifespan.PlatformHint == "" {
		t.Fatal("post-registration lifespan declaration changed")
	}
}

func TestConnectLoopInitialHeartbeatOrderProperty(t *testing.T) {
	for _, tc := range []struct {
		name    string
		storage bool
		binary  bool
	}{
		{"storage-enabled-binary", true, true},
		{"storage-disabled-text", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observations := make(chan initialHeartbeatObservation, 4)
			a := startInitialHeartbeatConnectFixture(t, tc.storage, tc.binary, observations)
			for generation := 1; generation <= 2; generation++ {
				got := awaitInitialHeartbeatObservation(t, observations)
				if got.generation != generation {
					t.Fatalf("connection generation = %d, want %d", got.generation, generation)
				}
				checkInitialHeartbeatFrames(t, a, got, tc.storage)
			}
		})
	}
}

// Gate the first WebSocket write only after the HTTP upgrade response has been
// read. This forces an actual transport write failure without TCP-close timing,
// sleeps, production hooks, or calling a newly introduced production helper.
type initialHeartbeatFailConn struct {
	net.Conn
	upgraded  atomic.Bool
	header    []byte
	attempts  atomic.Int32
	attempt   chan struct{}
	release   <-chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
}

func (c *initialHeartbeatFailConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 && !c.upgraded.Load() {
		c.header = append(c.header, p[:n]...)
		if bytes.Contains(c.header, []byte("\r\n\r\n")) {
			c.upgraded.Store(true)
			c.header = nil
		}
	}
	return n, err
}

func (c *initialHeartbeatFailConn) Write(p []byte) (int, error) {
	if c.upgraded.Load() {
		if c.attempts.Add(1) == 1 {
			close(c.attempt)
		}
		<-c.release
		return 0, errors.New("fixture rejected initial WebSocket write")
	}
	return c.Conn.Write(p)
}

func (c *initialHeartbeatFailConn) Close() error {
	err := c.Conn.Close()
	c.closeOnce.Do(func() { close(c.closed) })
	return err
}

func TestConnectLoopRejectsFailedInitialHeartbeatProperty(t *testing.T) {
	// This test is deliberately sequential: replace the gorilla dialer only
	// until the fixture's actual connectLoop has joined during cleanup.
	originalDialer := websocket.DefaultDialer
	dialer := *originalDialer
	dialer.Proxy = nil
	dialer.NetDial = nil
	dialer.HandshakeTimeout = 3 * time.Second
	var dials atomic.Int32
	first := make(chan *initialHeartbeatFailConn, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	dialer.NetDialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil || dials.Add(1) != 1 {
			return conn, err
		}
		gated := &initialHeartbeatFailConn{Conn: conn, attempt: make(chan struct{}), release: release, closed: make(chan struct{})}
		first <- gated
		return gated, nil
	}
	websocket.DefaultDialer = &dialer
	t.Cleanup(func() { websocket.DefaultDialer = originalDialer })
	observations := make(chan initialHeartbeatObservation, 4)
	a := startInitialHeartbeatConnectFixture(t, true, true, observations)
	// Release before the fixture cleanup joins the loop, including assertion
	// failures while the first production write is deliberately blocked.
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	var rejected *initialHeartbeatFailConn
	select {
	case rejected = <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("actual connect path did not dial the failure fixture")
	}
	select {
	case <-rejected.attempt:
	case <-time.After(5 * time.Second):
		t.Fatal("actual connect path did not attempt its initial write")
	}
	a.connMu.RLock()
	published := a.conn != nil
	a.connMu.RUnlock()
	if published {
		t.Fatal("connection was published before its initial heartbeat write succeeded")
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case <-rejected.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("failed initial heartbeat left its transport open")
	}
	failed := awaitInitialHeartbeatObservation(t, observations)
	if failed.generation != 1 || failed.err == nil || len(failed.frames) != 0 || rejected.attempts.Load() != 1 {
		t.Fatal("failed initial heartbeat reached startup producers or wrote application frames")
	}
	reconnected := awaitInitialHeartbeatObservation(t, observations)
	if reconnected.generation != 2 {
		t.Fatalf("connection generation = %d, want 2 after rejected initial write", reconnected.generation)
	}
	checkInitialHeartbeatFrames(t, a, reconnected, true)
}
