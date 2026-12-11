package fleet

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// Count actual socket writes, not just decoded peer frames. Handshake writes
// are reset before dispatch, so a rejected command must leave this at zero.
type queuedCancelConn struct {
	net.Conn
	writes         atomic.Int64
	registry       *ConnRegistry
	globalLockHeld atomic.Bool
}

func (c *queuedCancelConn) Write(p []byte) (int, error) {
	c.writes.Add(1)
	if c.registry != nil {
		if c.registry.mu.TryLock() {
			c.registry.mu.Unlock()
		} else {
			c.globalLockHeld.Store(true)
		}
		if c.registry.pendingMu.TryLock() {
			c.registry.pendingMu.Unlock()
		} else {
			c.globalLockHeld.Store(true)
		}
	}
	return c.Conn.Write(p)
}

func queuedCancelPair(t *testing.T) (*websocket.Conn, *websocket.Conn, *queuedCancelConn) {
	t.Helper()
	peers := make(chan *websocket.Conn, 1)
	probes := make(chan *queuedCancelConn, 1)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			peers <- conn
		}
	}))
	t.Cleanup(server.Close)
	dialer := websocket.Dialer{NetDialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		probe := &queuedCancelConn{Conn: conn}
		probes <- probe
		return probe, nil
	}}
	conn, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	peer := <-peers
	probe := <-probes
	probe.writes.Store(0)
	t.Cleanup(func() { _ = conn.Close(); _ = peer.Close() })
	return conn, peer, probe
}

type queuedCancelObserver struct{ calls atomic.Int64 }

func (o *queuedCancelObserver) ObserveTransfer(string, string, string, time.Duration, int, bool) {
	o.calls.Add(1)
}

func queuedCancelResult(t *testing.T, ch <-chan protocol.CommandResult) protocol.CommandResult {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(2 * time.Second):
		t.Fatal("pending command did not complete")
		return protocol.CommandResult{}
	}
}

// Invoke the same synchronous writer used by the public dispatch API, so the
// test can join its exit. Holding entry.mu establishes the queue barrier;
// completion of done proves there can be no later write from this dispatch.
// No sleep or negative-read timeout is used to infer that a frame was absent.
func TestQueuedCommandCancellationBeforeWriteProperty(t *testing.T) {
	for _, binary := range []bool{false, true} {
		for _, terminal := range []string{"cancel", "completed", "new-pending-same-id"} {
			t.Run(fmt.Sprintf("binary=%v/%s", binary, terminal), func(t *testing.T) {
				conn, _, probe := queuedCancelPair(t)
				r := NewConnRegistry(1)
				observer := &queuedCancelObserver{}
				r.SetTransport(observer, "core")
				if !r.Register("target", conn) {
					t.Fatal("register")
				}
				probe.registry = r
				r.mu.RLock()
				entry := r.byID["target"]
				r.mu.RUnlock()
				entry.SupportsBinary = binary
				cmd := protocol.Command{CmdID: "queued", Action: "exec", Params: map[string]string{"cmd": "echo queued"}}
				pr := &pendingResult{ch: make(chan protocol.CommandResult, 1), cmdID: cmd.CmdID, nodeID: "target", conn: conn, action: cmd.Action}
				r.pendingMu.Lock()
				r.pending[cmd.CmdID] = pr
				r.pendingMu.Unlock()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				entry.mu.Lock()
				locked := true
				defer func() {
					if locked {
						entry.mu.Unlock()
					}
				}()
				started, done := make(chan struct{}), make(chan struct{})
				go func() {
					close(started)
					r.writePendingCommand(ctx, entry, pr, cmd)
					close(done)
				}()
				<-started
				var replacement *pendingResult
				if terminal == "cancel" {
					// No cancellation callback is installed on this manually seeded
					// pending entry: the final gate must itself notice ctx.Err().
					cancel()
				} else {
					if !r.finishPending(pr, protocol.CommandResult{CmdID: cmd.CmdID, Output: "completed before write"}) {
						t.Fatal("complete queued dispatch")
					}
					if terminal == "new-pending-same-id" {
						replacement = &pendingResult{ch: make(chan protocol.CommandResult, 1), cmdID: cmd.CmdID, nodeID: "target", conn: conn, action: cmd.Action}
						r.pendingMu.Lock()
						r.pending[cmd.CmdID] = replacement
						r.pendingMu.Unlock()
					}
				}
				entry.mu.Unlock()
				locked = false
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Fatal("queued writer did not leave its final gate")
				}
				if got := probe.writes.Load(); got != 0 {
					t.Fatalf("terminal/cancelled queued command reached socket: writes=%d", got)
				}
				result := queuedCancelResult(t, pr.ch)
				want := "completed before write"
				if terminal == "cancel" {
					want = context.Canceled.Error()
				}
				if result.Success || result.CmdID != cmd.CmdID || result.Output != want {
					t.Fatalf("wrong terminal result: %+v", result)
				}
				select {
				case extra := <-pr.ch:
					t.Fatalf("duplicate terminal result: %+v", extra)
				default:
				}
				if replacement != nil {
					r.pendingMu.Lock()
					preserved := r.pending[cmd.CmdID] == replacement
					r.pendingMu.Unlock()
					if !preserved || r.PendingCount() != 1 {
						t.Fatal("retired queued writer consumed replacement pending dispatch")
					}
					r.finishPending(replacement, protocol.CommandResult{CmdID: cmd.CmdID, Output: "test cleanup"})
				}
				if r.PendingCount() != 0 || r.DeliverResultFrom("target", conn, protocol.CommandResult{CmdID: cmd.CmdID, Success: true}) {
					t.Fatal("rejected queued dispatch remained deliverable")
				}
				if observer.calls.Load() != 0 {
					t.Fatal("rejected queued dispatch invoked transport observer")
				}
			})
		}
	}
}

func TestSendCommandMultiplexedContextCancelsQueuedPending(t *testing.T) {
	conn, _, probe := queuedCancelPair(t)
	r := NewConnRegistry(1)
	observer := &queuedCancelObserver{}
	r.SetTransport(observer, "core")
	if !r.Register("target", conn) {
		t.Fatal("register")
	}
	r.mu.RLock()
	entry := r.byID["target"]
	r.mu.RUnlock()
	entry.mu.Lock()
	defer entry.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := protocol.Command{CmdID: "context-cancel", Action: "exec"}
	resultCh := r.SendCommandMultiplexedContext(ctx, "target", cmd)
	if r.PendingCount() != 1 {
		t.Fatal("dispatch was not queued")
	}
	cancel()
	result := queuedCancelResult(t, resultCh)
	if result.Success || result.CmdID != cmd.CmdID || result.Output != context.Canceled.Error() || r.PendingCount() != 0 {
		t.Fatalf("cancellation did not retire queued pending result: %+v", result)
	}
	if probe.writes.Load() != 0 || r.DeliverResultFrom("target", conn, protocol.CommandResult{CmdID: cmd.CmdID, Success: true}) || observer.calls.Load() != 0 {
		t.Fatal("cancelled queued dispatch wrote or accepted a late result/observer callback")
	}
}

func TestSendCommandMultiplexedContextAlreadyCancelledHasNoEffects(t *testing.T) {
	r := NewConnRegistry(1)
	observer := &queuedCancelObserver{}
	r.SetTransport(observer, "core")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := queuedCancelResult(t, r.SendCommandMultiplexedContext(ctx, "offline", protocol.Command{CmdID: "pre-cancelled", Action: "exec"}))
	if result.Success || result.Output != context.Canceled.Error() || r.PendingCount() != 0 || observer.calls.Load() != 0 {
		t.Fatalf("already cancelled dispatch had effects: %+v", result)
	}
}

func TestSendCommandMultiplexedContextWritesLiveCommandWithoutGlobalLocks(t *testing.T) {
	for _, binary := range []bool{false, true} {
		t.Run(fmt.Sprintf("binary=%v", binary), func(t *testing.T) {
			conn, peer, probe := queuedCancelPair(t)
			r := NewConnRegistry(1)
			observer := &queuedCancelObserver{}
			r.SetTransport(observer, "core")
			if !r.Register("target", conn) {
				t.Fatal("register")
			}
			r.mu.RLock()
			entry := r.byID["target"]
			r.mu.RUnlock()
			entry.SupportsBinary = binary
			probe.registry = r
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cmd := protocol.Command{CmdID: "live", Action: "exec", Params: map[string]string{"cmd": "echo live"}}
			resultCh := r.SendCommandMultiplexedContext(ctx, "target", cmd)
			_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
			kind, data, err := peer.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
			wantKind, wantData := websocket.TextMessage, protocol.MarshalEnv(env)
			if binary {
				wantKind, wantData = websocket.BinaryMessage, protocol.MarshalEnvBinary(env)
			}
			if kind != wantKind || !bytes.Equal(data, wantData) || probe.writes.Load() == 0 {
				t.Fatal("live dispatch changed command wire encoding")
			}
			if probe.globalLockHeld.Load() {
				t.Fatal("socket I/O held a global registry lock")
			}
			result := protocol.CommandResult{CmdID: cmd.CmdID, Success: true, Output: "live result"}
			if !r.DeliverResultFrom("target", conn, result) || r.DeliverResultFrom("target", conn, result) {
				t.Fatal("live dispatch did not require exactly one bound completion")
			}
			got := queuedCancelResult(t, resultCh)
			cancel()
			if !got.Success || got.Output != result.Output || r.PendingCount() != 0 || observer.calls.Load() != 1 {
				t.Fatalf("live result or observer semantics changed: %+v", got)
			}
			select {
			case extra := <-resultCh:
				t.Fatalf("cancellation duplicated completed result: %+v", extra)
			default:
			}
		})
	}
}
