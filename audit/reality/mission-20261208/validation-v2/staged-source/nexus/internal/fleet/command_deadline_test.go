package fleet

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// Isolate the same lifecycle setup used by dispatch so synctest advances timers
// without real network I/O. The socket is only an origin-identity token here.
func commandDeadlinePending(ctx context.Context) (*ConnRegistry, *pendingResult) {
	r := NewConnRegistry(1)
	conn := &websocket.Conn{}
	entry := &ConnEntry{NodeID: "deadline-node", Conn: conn}
	r.byID[entry.NodeID] = entry
	r.byConn[conn] = entry
	pr := &pendingResult{
		ch:     make(chan protocol.CommandResult, 1),
		cmdID:  "deadline-command",
		nodeID: entry.NodeID,
		conn:   conn,
		action: "exec",
	}
	r.pendingMu.Lock()
	r.startPendingLocked(ctx, pr)
	r.pendingMu.Unlock()
	return r, pr
}

func commandDeadlineAssertNoResult(t *testing.T, pr *pendingResult) {
	t.Helper()
	select {
	case result := <-pr.ch:
		t.Fatalf("unexpected result: %+v", result)
	default:
	}
}

func commandDeadlineAssertPending(t *testing.T, r *ConnRegistry, pr *pendingResult) {
	t.Helper()
	if got := r.PendingCount(); got != 1 {
		t.Fatalf("pending count = %d, want 1", got)
	}
	commandDeadlineAssertNoResult(t, pr)
}

func commandDeadlineAssertResult(t *testing.T, r *ConnRegistry, pr *pendingResult, success bool, output string) {
	t.Helper()
	select {
	case result := <-pr.ch:
		if result.CmdID != pr.cmdID || result.Success != success || result.Output != output {
			t.Fatalf("wrong terminal result: %+v; want success=%v output=%q", result, success, output)
		}
	default:
		t.Fatal("terminal result missing")
	}
	if got := r.PendingCount(); got != 0 {
		t.Fatalf("pending count = %d after completion, want 0", got)
	}
	late := protocol.CommandResult{CmdID: pr.cmdID, Success: true, Output: "late"}
	if r.DeliverResultFrom(pr.nodeID, pr.conn, late) || r.finishPending(pr, late) {
		t.Fatal("completed command accepted a second terminal result")
	}
	commandDeadlineAssertNoResult(t, pr)
}

// Exercise the public dispatch path with the existing WebSocket helper as well
// as the isolated virtual-time lifecycle tests below.
func TestSendCommandMultiplexedContextDeadlineTimerSelection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout time.Duration
	}{
		{name: "longer", timeout: 2 * time.Minute},
		{name: "shorter", timeout: 5 * time.Second},
		{name: "no-deadline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, peer, _ := queuedCancelPair(t)
			r := NewConnRegistry(1)
			if !r.Register("deadline-node", conn) {
				t.Fatal("register")
			}
			var ctx context.Context
			var cancel context.CancelFunc
			if tc.timeout == 0 {
				ctx, cancel = context.WithCancel(context.Background())
			} else {
				ctx, cancel = context.WithTimeout(context.Background(), tc.timeout)
			}
			defer cancel()
			cmd := protocol.Command{CmdID: "deadline-command", Action: "exec"}
			resultCh := r.SendCommandMultiplexedContext(ctx, "deadline-node", cmd)
			r.pendingMu.Lock()
			pr := r.pending[cmd.CmdID]
			r.pendingMu.Unlock()
			if pr == nil || (pr.timer != nil) != (tc.timeout == 0) || pr.stopCancel == nil {
				t.Fatal("dispatch did not select the context deadline or no-deadline fallback")
			}
			_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, _, err := peer.ReadMessage(); err != nil {
				t.Fatal(err)
			}
			result := protocol.CommandResult{CmdID: cmd.CmdID, Success: true, Output: "done"}
			if !r.DeliverResultFrom("deadline-node", conn, result) {
				t.Fatal("bound result was rejected")
			}
			if resultCh != (<-chan protocol.CommandResult)(pr.ch) {
				t.Fatal("dispatch returned a different result channel")
			}
			commandDeadlineAssertResult(t, r, pr, true, "done")
		})
	}
}

func TestCommandDeadlineLongerThanSafetyFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		r, pr := commandDeadlinePending(ctx)
		if pr.timer != nil {
			t.Fatal("explicit deadline installed a redundant 60s timer")
		}
		time.Sleep(60 * time.Second)
		synctest.Wait()
		commandDeadlineAssertPending(t, r, pr)
		time.Sleep(60*time.Second - time.Nanosecond)
		synctest.Wait()
		commandDeadlineAssertPending(t, r, pr)
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		commandDeadlineAssertResult(t, r, pr, false, context.DeadlineExceeded.Error())
	})
}

func TestCommandDeadlineShorterThanSafetyFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		r, pr := commandDeadlinePending(ctx)
		if pr.timer != nil {
			t.Fatal("explicit deadline installed a redundant 60s timer")
		}
		time.Sleep(5*time.Second - time.Nanosecond)
		synctest.Wait()
		commandDeadlineAssertPending(t, r, pr)
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		commandDeadlineAssertResult(t, r, pr, false, context.DeadlineExceeded.Error())
		time.Sleep(time.Minute)
		synctest.Wait()
		commandDeadlineAssertNoResult(t, pr)
	})
}

func TestCommandDeadlineWithoutDeadlineFallback(t *testing.T) {
	for _, name := range []string{"background", "cancelable"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var ctx context.Context = context.Background()
				if name == "cancelable" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithCancel(ctx)
					defer cancel()
				}
				r, pr := commandDeadlinePending(ctx)
				if pr.timer == nil {
					t.Fatal("context without deadline lost its safety timer")
				}
				time.Sleep(60*time.Second - time.Nanosecond)
				synctest.Wait()
				commandDeadlineAssertPending(t, r, pr)
				time.Sleep(time.Nanosecond)
				synctest.Wait()
				commandDeadlineAssertResult(t, r, pr, false, "command timed out after 60s")
			})
		})
	}
}

func TestCommandDeadlineCancellationCleanup(t *testing.T) {
	for _, name := range []string{"deadline", "no-deadline"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var ctx context.Context
				var cancel context.CancelFunc
				if name == "deadline" {
					ctx, cancel = context.WithTimeout(context.Background(), 2*time.Minute)
				} else {
					ctx, cancel = context.WithCancel(context.Background())
				}
				defer cancel()
				r, pr := commandDeadlinePending(ctx)
				cancel()
				synctest.Wait()
				commandDeadlineAssertResult(t, r, pr, false, context.Canceled.Error())
				if pr.timer != nil && pr.timer.Stop() {
					t.Fatal("cancellation left the safety timer active")
				}
				time.Sleep(3 * time.Minute)
				synctest.Wait()
				commandDeadlineAssertNoResult(t, pr)
			})
		})
	}
}

func TestCommandResultStopsDeadlineCallbacks(t *testing.T) {
	for _, completion := range []string{"bound-result", "finish-pending"} {
		t.Run(completion, func(t *testing.T) {
			for _, name := range []string{"deadline", "no-deadline"} {
				t.Run(name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						var ctx context.Context
						var cancel context.CancelFunc
						if name == "deadline" {
							ctx, cancel = context.WithTimeout(context.Background(), 2*time.Minute)
						} else {
							ctx, cancel = context.WithCancel(context.Background())
						}
						defer cancel()
						r, pr := commandDeadlinePending(ctx)
						if (pr.timer == nil) != (name == "deadline") || pr.stopCancel == nil {
							t.Fatal("wrong lifecycle setup")
						}
						stopCancel := pr.stopCancel
						cancelStopped := false
						pr.stopCancel = func() bool {
							cancelStopped = stopCancel()
							return cancelStopped
						}
						result := protocol.CommandResult{CmdID: pr.cmdID, Success: true, Output: "done"}
						if r.DeliverResultFrom("other-node", pr.conn, result) || r.DeliverResultFrom(pr.nodeID, &websocket.Conn{}, result) {
							t.Fatal("unbound result completed the command")
						}
						commandDeadlineAssertPending(t, r, pr)
						var delivered bool
						if completion == "bound-result" {
							delivered = r.DeliverResultFrom(pr.nodeID, pr.conn, result)
						} else {
							delivered = r.finishPending(pr, result)
						}
						if !delivered || !cancelStopped {
							t.Fatal("completion did not stop the context callback")
						}
						if pr.timer != nil && pr.timer.Stop() {
							t.Fatal("completion left the safety timer active")
						}
						commandDeadlineAssertResult(t, r, pr, true, "done")
						cancel()
						time.Sleep(3 * time.Minute)
						synctest.Wait()
						commandDeadlineAssertNoResult(t, pr)
					})
				})
			}
		})
	}
}
